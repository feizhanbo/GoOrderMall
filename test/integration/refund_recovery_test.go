//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	audit "ordersys/internal/modules/audit/api"
	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	pay "ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
	"testing"
	"time"
)

func actorRefund(key string) audit.RefundActor {
	return audit.RefundActor{ID: 1, Key: key, Request: "test", Trace: "refund"}
}
func runRefund(t *testing.T, p *catalog, w db.RefundWorker) {
	t.Helper()
	p.exec(t, "UPDATE payment_refund SET next_check_at=UTC_TIMESTAMP(3) WHERE status IN ('PROCESSING','PENDING','UNKNOWN')")
	if ok, e := w.Once(context.Background()); e != nil || !ok {
		t.Fatal(ok, e)
	}
}
func TestRefundRecovery(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no, item := refundPaid(t, p, o, s, ch)
	r := order.RefundService{Store: o.Store, Payment: s.Store}
	w := db.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	partial := func(n uint64) od.Apply {
		return od.Apply{Reason: "test", Type: "PARTIAL", Items: []od.RefundLine{{ID: item, Qty: n}}}
	}
	var winner int
	var accepted int
	results := make([]order.Refund, 5)
	for i, e := range cartRace(5, func(i int) error {
		var err error
		results[i], _, err = r.Apply(ctx, 1, no, fmt.Sprint(i), "trace", partial(1))
		return err
	}) {
		if e == nil {
			winner = i
			accepted++
		} else if e.Error() != "REFUND_IN_PROGRESS" {
			t.Fatal(e)
		}
	}
	if accepted != 1 {
		t.Fatal(accepted)
	}
	id := results[winner].No
	p.exec(t, "UPDATE order_main SET refund_deadline=UTC_TIMESTAMP(3)")
	if _, _, e := r.Review(ctx, actorRefund("review"), id, "approve", order.Decision{Reason: "review"}); e != nil {
		t.Fatal(e)
	}
	if ok, e := r.Once(ctx); e != nil || !ok {
		t.Fatal(ok, e)
	}
	runRefund(t, p, w)
	p.exec(t, "UPDATE payment_refund SET accepted_at=UTC_TIMESTAMP(3)-INTERVAL 24 HOUR")
	runRefund(t, p, w)
	invCount(t, p.riskFixture, "payment_refund WHERE manual_at IS NOT NULL AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),next_check_at) BETWEEN 1780 AND 1800", 1)
	if _, _, e := ch.TriggerRefund(ctx, actorRefund("unknown"), id, mock.Scenario{Kind: "UNKNOWN", Reason: "test"}); e != nil {
		t.Fatal(e)
	}
	runRefund(t, p, w)
	p.exec(t, "UPDATE payment_refund SET unknown_since=UTC_TIMESTAMP(3)-INTERVAL 30 MINUTE")
	runRefund(t, p, w)
	invCount(t, p.riskFixture, "payment_refund WHERE status='UNKNOWN' AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),next_check_at) BETWEEN 280 AND 300", 1)
	if e := r.Sync(ctx, id); e != nil {
		t.Fatal(e)
	}
	if _, _, e := r.Apply(ctx, 1, no, "another", "trace", partial(1)); e == nil || e.Error() != "REFUND_IN_PROGRESS" {
		t.Fatal(e)
	}
	if _, e := w.Manual(ctx, actorRefund("retry"), id, "retry", "test"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_item WHERE refunding_qty=1 AND refunded_qty=0", 1)
	invCount(t, p.riskFixture, "refund_attempt", 1)
	if _, _, e := ch.TriggerRefund(ctx, actorRefund("failed"), id, mock.Scenario{Kind: "FAILURE", Reason: "test"}); e != nil {
		t.Fatal(e)
	}
	if _, e := w.Manual(ctx, actorRefund("query"), id, "query", "test"); e != nil {
		t.Fatal(e)
	}
	if e := r.Sync(ctx, id); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='PAID' AND refunding_amount=0", 1)
	invCount(t, p.riskFixture, "order_refund WHERE status='FAILED' AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),reapply_until) BETWEEN 604740 AND 604800", 1)
	for _, x := range []od.Apply{partial(2), {Type: "FULL", Reason: "test"}} {
		if _, _, e := r.Apply(ctx, 1, no, "excess", "trace", x); e == nil || e.Error() != "REFUND_EXPIRED" {
			t.Fatal(e)
		}
	}
	v, _, e := r.Apply(ctx, 1, no, "extend", "trace", partial(1))
	if e != nil {
		t.Fatal(e)
	}
	errs := cartRace(2, func(i int) error {
		_, _, e := r.Review(ctx, actorRefund(fmt.Sprint(i)), v.No, []string{"approve", "reject"}[i], []order.Decision{{Reason: "approve"}, {Code: "OTHER", Reject: "reject"}}[i])
		return e
	})
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatal(errs)
	}
	invCount(t, p.riskFixture, "refund_review", 2)
	invCount(t, p.riskFixture, "order_refund_credit WHERE quantity=1", 1)
}

func TestRefundSystem(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "system")
	v, _, e := s.Create(ctx, 1, no, "pay")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "r"}, v.No, "ok", mock.Scenario{Kind: "SUCCESS", Reason: "fixture"}); e != nil {
		t.Fatal(e)
	}
	if _, _, e = o.Cancel(ctx, 1, no, "key", "reason", "trace"); e != nil {
		t.Fatal(e)
	}
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	if e = closer.Finish(ctx, no, "test"); e != nil {
		t.Fatal(e)
	}
	var id string
	if e = p.db.Get(&id, "SELECT refund_no FROM payment_refund"); e != nil {
		t.Fatal(e)
	}
	w := db.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	r := order.RefundService{Store: o.Store, Payment: s.Store}
	if ok, e := r.Once(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	for i := 0; i <= 5; i++ {
		runRefund(t, p, w)
		if _, _, e = ch.TriggerRefund(ctx, actorRefund(fmt.Sprint(i)), id, mock.Scenario{Kind: "FAILURE", Reason: "test"}); e != nil {
			t.Fatal(e)
		}
		if i == 5 {
			var n domain.Notice
			var raw []byte
			if e = p.db.Get(&raw, "SELECT notice FROM payment_refund_delivery WHERE JSON_UNQUOTE(JSON_EXTRACT(notice,'$.channel_refund_no'))=(SELECT active_request FROM payment_refund)"); e != nil {
				t.Fatal(e)
			}
			if e = json.Unmarshal(raw, &n); e != nil {
				t.Fatal(e)
			}
			alerts := new(refundAlerts)
			store := s.Store
			store.RefundLog = alerts
			for j := 0; j < 2; j++ {
				if e = store.RefundCallback(ctx, n); e != nil {
					t.Fatal(e)
				}
			}
			if alerts.count != 1 {
				t.Fatal("expected one callback escalation", alerts.count)
			}
		} else {
			runRefund(t, p, w)
		}
		if i < 5 {
			seconds := []int{60, 300, 900, 1800, 3600}[i]
			invCount(t, p.riskFixture, fmt.Sprintf("payment_refund WHERE status='PENDING' AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),next_check_at) BETWEEN %d AND %d", seconds-15, seconds), 1)
		}
	}
	invCount(t, p.riskFixture, "payment_refund WHERE manual_at IS NOT NULL AND status='FAILED' AND auto_retries=5", 1)
	invCount(t, p.riskFixture, "refund_attempt", 6)
	p.exec(t, "UPDATE payment_mock_refund SET resolved=0")
	if _, e = w.Manual(ctx, actorRefund("bad"), id, "retry", "not fixed"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	p.exec(t, "UPDATE payment_mock_refund SET resolved=1")
	ok := 0
	for _, err := range cartRace(4, func(i int) error { _, e := w.Manual(ctx, actorRefund(fmt.Sprint(i)), id, "retry", "fixed"); return e }) {
		if err == nil {
			ok++
		} else if !errors.Is(err, domain.Conflict) && !errors.Is(err, domain.Missing) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatal(ok)
	}
	runRefund(t, p, w)
	invCount(t, p.riskFixture, "refund_attempt WHERE attempt_kind='MANUAL'", 1)
	if _, _, e = ch.TriggerRefund(ctx, actorRefund("success"), id, mock.Scenario{Kind: "DROP", Reason: "test"}); e != nil {
		t.Fatal(e)
	}
	runRefund(t, p, w)
	invCount(t, p.riskFixture, "payment_refund WHERE status='SUCCEEDED' AND auto_retries=5", 1)
	// Simulate a delayed Order association while the money event is already available.
	p.exec(t, "UPDATE order_payment_exception SET detail=NULL")
	ev := closeEvent(t, p, no, "RefundSucceeded")
	if e = r.Consume(ctx, ev); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_refund_receipt WHERE status='WAITING'", 1)
	if _, e = p.db.Exec("UPDATE order_payment_exception SET detail=JSON_OBJECT('refund_no',?)", id); e != nil {
		t.Fatal(e)
	}
	if ok, e := r.Once(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	invCount(t, p.riskFixture, "order_payment_exception WHERE status='REFUND_SUCCEEDED'", 1)
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSED' AND refunded_amount=0", 1)
	mq, q := broker(t)
	mq.Timeout = 8 * time.Second
	if e = mq.DeclareSubscription(ctx, q, "#"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: p.db.DB, Timeout: 5 * time.Second}, Publisher: mq, Owner: "refund", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 50, MaxAttempts: 10}
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 50; i++ {
		seen := false
		_, err := mq.ConsumeOne(ctx, q, func(c context.Context, x event.Envelope) error {
			if x.EventType != "RefundSucceeded" {
				return nil
			}
			seen = true
			return r.Consume(c, x)
		})
		if err != nil {
			t.Fatal(err)
		}
		if seen {
			return
		}
	}
	t.Fatal("missing refund event")
}

type refundAlerts struct{ count int }

func (l *refundAlerts) Log(level, msg string, fields map[string]any) {
	if level == "error" && fields["refund_no"] != nil {
		l.count++
	}
}
