//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	pay "ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	"ordersys/internal/shared/contract"
	"testing"
	"time"
)

type offlineStatement struct{}

func (offlineStatement) Bills(context.Context, string, string, int) ([]domain.Bill, error) {
	return nil, errors.New("offline")
}

func TestReconcilePayment(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	rec := pay.Reconciler{Store: s.Store, Provider: ch, Orders: o.Store, Log: p.log}
	run := func() {
		t.Helper()
		p.exec(t, "UPDATE payment_reconcile_cursor SET next_at=UTC_TIMESTAMP(3)")
		_, e := rec.Once(ctx, "PAYMENT")
		must(e)
	}
	no := payable(t, o, "bill")
	m, _, e := s.Create(ctx, 1, no, "bill")
	must(e)
	trigger := func(k string) {
		_, _, e := ch.Trigger(ctx, mock.Actor{ID: 1, Request: "bill"}, m.No, k, mock.Scenario{Kind: k, Reason: "test"})
		must(e)
	}
	trigger("UNKNOWN")
	_, e = s.Verify(ctx, m.No)
	must(e)
	p.exec(t, "UPDATE payment_order SET unknown_since=UTC_TIMESTAMP(3)-INTERVAL 31 MINUTE")
	_, e = s.Verify(ctx, m.No)
	must(e)
	rec.Provider = offlineStatement{}
	for i := 0; i < 2; i++ {
		p.exec(t, "UPDATE payment_reconcile_cursor SET next_at=UTC_TIMESTAMP(3)")
		if _, e = rec.Once(ctx, "PAYMENT"); e == nil {
			t.Fatal("channel unavailable")
		}
	}
	invCount(t, p.riskFixture, "payment_order WHERE status='UNKNOWN' AND manual_at IS NOT NULL", 1)
	invCount(t, p.riskFixture, "payment_reconcile_result", 0)
	rec.Provider = ch
	run()
	invCount(t, p.riskFixture, "payment_reconcile_result WHERE disposition='MANUAL'", 1)
	trigger("DROP")
	p.exec(t, "UPDATE payment_mock_channel SET amount=amount+1")
	run()
	run()
	invCount(t, p.riskFixture, "payment_reconcile_result WHERE reason='AMOUNT_MISMATCH'", 1)
	invCount(t, p.riskFixture, "payment_trade", 0)
	p.exec(t, "UPDATE payment_mock_channel SET amount=amount-1")
	run()
	invCount(t, p.riskFixture, "payment_reconcile_result WHERE disposition='RECOVERED'", 1)
	run()
	records, e := s.Store.Reconciliation(ctx, "PAYMENT", m.No)
	must(e)
	if len(records) != 1 || records[0].Disposition != "MATCHED" || records[0].Detected == nil || records[0].LocalAmount == nil || *records[0].LocalAmount != m.Amount {
		t.Fatal(records)
	}
	invCount(t, p.riskFixture, "payment_trade", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 1)
	invCount(t, p.riskFixture, "payment_reconcile_cursor WHERE next_at>UTC_TIMESTAMP(3)+INTERVAL 4 MINUTE", 1)
	consumer := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	must(consumer.Consume(ctx, closeEvent(t, p, no, "PaymentSucceeded")))
	invCount(t, p.riskFixture, "order_main WHERE status='PAID'", 1)
	p.exec(t, "UPDATE payment_mock_channel SET scenario='DOUBLE_CHARGE'")
	run()
	invCount(t, p.riskFixture, "payment_reconcile_result WHERE reason='TRADE_MISMATCH'", 1)
	invCount(t, p.riskFixture, "payment_trade", 1)
}

func TestReconcileRefund(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no, _ := refundPaid(t, p, o, s, ch)
	r := order.RefundService{Store: o.Store, Payment: s.Store}
	w := db.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	v, _, e := r.Apply(ctx, 1, no, "bill", "trace", od.Apply{Reason: "test", Type: "FULL"})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = r.Review(ctx, actorRefund("review"), v.No, "approve", order.Decision{Reason: "test"}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Once(ctx); e != nil {
		t.Fatal(e)
	}
	runRefund(t, p, w)
	trigger := func(k string) {
		if _, _, e := ch.TriggerRefund(ctx, actorRefund(k), v.No, mock.Scenario{Kind: k, Reason: "test"}); e != nil {
			t.Fatal(e)
		}
	}
	trigger("UNKNOWN")
	runRefund(t, p, w)
	trigger("DROP")
	rec := pay.Reconciler{Store: s.Store, Provider: ch, Orders: o.Store, Log: p.log}
	for i := 0; i < 2; i++ {
		p.exec(t, "UPDATE payment_reconcile_cursor SET next_at=UTC_TIMESTAMP(3)")
		if _, e = rec.Once(ctx, "REFUND"); e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "payment_refund WHERE status='SUCCEEDED'", 1)
	invCount(t, p.riskFixture, "refund_attempt", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='RefundSucceeded'", 1)
	if e = r.Sync(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='REFUNDED' AND refunded_amount=paid_amount", 1)
}

func TestReconcileCallbackRace(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "query-race")
	m, _, err := s.Create(ctx, 1, no, "query-race")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "race"}, m.No, "control", mock.Scenario{Kind: "SUCCESS", Reason: "race"}); err != nil {
		t.Fatal(err)
	}
	ns, err := ch.Notices(ctx, m.No)
	if err != nil || len(ns) != 1 {
		t.Fatal(ns, err)
	}
	x := ns[0]
	n := domain.Notice{Event: x.Event, Payment: x.Payment, Trade: x.Trade, Order: x.Order, Env: x.Environment, Merchant: domain.Merchant, App: domain.App, Currency: "CNY", Amount: x.Amount, Status: x.Status, At: contract.Timestamp{Time: x.OccurredAt}}

	rec := pay.Reconciler{Store: s.Store, Provider: ch, Orders: o.Store, Log: p.log}
	for _, e := range cartRace(5, func(i int) error {
		if i%2 == 0 {
			_, e := rec.Once(ctx, "PAYMENT")
			return e
		}
		return s.Store.Callback(ctx, n)
	}) {
		if e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "payment_trade", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 1)
}

func TestReconcilePages(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	rec := pay.Reconciler{Store: s.Store, Provider: ch, Orders: o.Store, Log: p.log}
	for i := 0; i < 35; i++ {
		_, e := p.db.ExecContext(ctx, "INSERT INTO payment_mock_refund(request_no,refund_no,environment,status,amount,occurred_at) VALUES(?,?,?,'SUCCEEDED',1,UTC_TIMESTAMP(3))", fmt.Sprintf("r%03d", i), fmt.Sprintf("n%d", i), s.Store.Env)
		if e != nil {
			t.Fatal(e)
		}
	}
	batch, e := s.Store.BeginChecks(ctx, "REFUND")
	if e != nil {
		t.Fatal(e)
	}
	p.exec(t, "UPDATE payment_reconcile_cursor SET next_at=UTC_TIMESTAMP(3)")
	if more, e := rec.Once(ctx, "REFUND"); e != nil || !more {
		t.Fatal(more, e)
	}
	if e = s.Store.FinishChecks(ctx, batch, nil, "", time.Minute); e == nil {
		t.Fatal("stale lease")
	}
	if more, e := rec.Once(ctx, "REFUND"); e != nil || more {
		t.Fatal(more, e)
	}
	invCount(t, p.riskFixture, "payment_reconcile_result WHERE disposition='MANUAL' AND reason='LOCAL_MISSING'", 35)
	invCount(t, p.riskFixture, "payment_refund", 0)
}
