//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	order "ordersys/internal/modules/order/application"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/modules/payment/mock"
	payhttp "ordersys/internal/modules/payment/transport/http"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
)

const testKey = "callback-test-only-0123456789abcdef"

func TestCallbackChain(t *testing.T) {
	p, f, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "cb")
	m, _, e := s.Create(ctx, 1, no, "pay")
	if e != nil {
		t.Fatal(e)
	}
	payhttp.Callback(f.router, s.Store, testKey)
	_, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "cb"}, m.No, "trigger", mock.Scenario{Kind: "OUT_OF_ORDER", Reason: "test"})
	if e != nil {
		t.Fatal(e)
	}
	ns, e := ch.Notices(ctx, m.No)
	if e != nil || len(ns) != 2 {
		t.Fatal(e)
	}
	x := ns[0]
	n := domain.Notice{Event: x.Event, Payment: x.Payment, Trade: x.Trade, Order: x.Order, Env: x.Environment, Merchant: domain.Merchant, App: domain.App, Currency: "CNY", Amount: x.Amount, Status: x.Status, At: contract.Timestamp{Time: x.OccurredAt}}
	wire := map[string]json.RawMessage{}
	call := func(v domain.Notice, key string, want int) {
		t.Helper()
		b := mustJSON(t, v)
		r := httptest.NewRequest("POST", domain.Path, bytes.NewReader(b))
		stamp := domain.Now().Format("2006-01-02T15:04:05.000Z")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Mock-Timestamp", stamp)
		r.Header.Set("X-Mock-Signature", domain.Sign(key, stamp, b))
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d %s", w.Code, want, w.Body.String())
		}
		wire[fmt.Sprint(want)] = w.Body.Bytes()
	}
	call(n, "wrong", 401)
	bad := n
	bad.Amount++
	call(bad, testKey, 409)
	bad = n
	bad.Merchant = "other"
	call(bad, testKey, 409)
	bad = n
	bad.App = "other"
	call(bad, testKey, 409)
	bad = n
	bad.Env = "local"
	call(bad, testKey, 409)
	bad = n
	bad.Currency = "USD"
	call(bad, testKey, 409)
	bad = n
	bad.Status = "INVALID"
	call(bad, testKey, 400)
	bad = n
	bad.Payment = "absent"
	call(bad, testKey, 404)
	invCount(t, p.riskFixture, "payment_callback_log", 0)
	invCount(t, p.riskFixture, "payment_trade", 0)
	p.exec(t, "CREATE TRIGGER cb_fault BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fault'")
	call(n, testKey, 503)
	invCount(t, p.riskFixture, "payment_callback_log", 0)
	invCount(t, p.riskFixture, "payment_trade", 0)
	invCount(t, p.riskFixture, "payment_order WHERE status='PROCESSING'", 1)
	p.exec(t, "DROP TRIGGER cb_fault")
	// Drop the first successful HTTP acknowledgement after the handler commits.
	var lost atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lost.Swap(true) {
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, r)
			if rec.Code != 200 {
				t.Error(rec.Code)
			}
			w.WriteHeader(503)
			return
		}
		f.router.ServeHTTP(w, r)
	}))
	defer server.Close()
	delivery := mock.Delivery{Channel: ch, Origin: server.URL, Key: testKey}
	send := func() {
		t.Helper()
		if ok, e := delivery.Once(ctx); e != nil || !ok {
			t.Fatal(ok, e)
		}
	}
	send()
	invCount(t, p.riskFixture, "payment_mock_delivery WHERE attempts=1 AND status='PENDING'", 1)
	invCount(t, p.riskFixture, "payment_trade", 1)
	p.exec(t, "UPDATE payment_mock_delivery SET next_at=UTC_TIMESTAMP(3)")
	send()
	send()
	invCount(t, p.riskFixture, "payment_mock_delivery WHERE status='DELIVERED'", 1)
	call(n, testKey, 200)
	bad = n
	bad.Status = "FAILED"
	call(bad, testKey, 409)
	invCount(t, p.riskFixture, "payment_callback_log", 2)
	invCount(t, p.riskFixture, "payment_order WHERE status='SUCCEEDED'", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 1)
	mq, q := broker(t)
	mq.Timeout = 8 * time.Second
	if e = mq.DeclareSubscription(ctx, q, "#"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: p.db.DB, Timeout: 5 * time.Second}, Publisher: mq, Owner: "callback", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 50, MaxAttempts: 10}
	consumer := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	stock := invService(t, p.riskFixture)
	fail := errors.New("lost ACK")
	consume := func(kind string, fn func(context.Context, event.Envelope) error) error {
		t.Helper()
		for i := 0; i < 20; i++ {
			seen := false
			ok, err := mq.ConsumeOne(ctx, q, func(c context.Context, v event.Envelope) error {
				if v.EventType != kind {
					return nil
				}
				seen = true
				wire[kind] = mustJSON(t, v)
				return fn(c, v)
			})
			if seen || err != nil {
				return err
			}
			if !ok {
				time.Sleep(50 * time.Millisecond)
			}
		}
		return errors.New("missing " + kind)
	}
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	e = consume("PaymentSucceeded", func(c context.Context, v event.Envelope) error {
		if err := consumer.Consume(c, v); err != nil {
			return err
		}
		return fail
	})
	if !errors.Is(e, fail) {
		t.Fatal(e)
	}
	if e = consume("PaymentSucceeded", consumer.Consume); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='PAID' AND paid_amount=payable_amount AND refund_deadline=DATE_ADD(paid_at,INTERVAL 30 DAY)", 1)
	state, err := o.Detail(ctx, 1, no, true)
	if err != nil {
		t.Fatal(err)
	}
	wire["state"] = mustJSON(t, state)
	invCount(t, p.riskFixture, "order_status_log WHERE to_status='PAID'", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderPaid'", 1)
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	p.exec(t, "CREATE TRIGGER inventory_fault BEFORE INSERT ON inventory_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fault'")
	if e = consume("OrderPaid", stock.ConsumePaid); e == nil {
		t.Fatal("stock error ignored")
	}
	invCount(t, p.riskFixture, "inbox_events WHERE event_type='OrderPaid'", 0)
	invCount(t, p.riskFixture, "inventory_reservation WHERE status='RESERVED'", 1)
	p.exec(t, "DROP TRIGGER inventory_fault")
	if e = consume("OrderPaid", stock.ConsumePaid); e != nil {
		t.Fatal(e)
	}
	var paid event.Envelope
	if e = json.Unmarshal(wire["OrderPaid"], &paid); e != nil {
		t.Fatal(e)
	}
	if e = stock.ConsumePaid(ctx, paid); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "inventory_stock WHERE sku_id=1 AND reserved_stock=0 AND sold_stock=1 AND available_stock=49", 1)
	invCount(t, p.riskFixture, "inventory_ledger WHERE operation_type='CONFIRM'", 1)
	wire["notice"] = mustJSON(t, n)
	if file := os.Getenv("ORDERSYS_CALLBACK_FIXTURES"); file != "" {
		if e = os.WriteFile(file, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func TestCallbackWinner(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "double")
	m, _, e := s.Create(ctx, 1, no, "pay")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "cb"}, m.No, "double", mock.Scenario{Kind: "DOUBLE_CHARGE", Reason: "test"}); e != nil {
		t.Fatal(e)
	}
	ns, e := ch.Notices(ctx, m.No)
	if e != nil || len(ns) != 2 {
		t.Fatal(e)
	}
	if _, e = s.Verify(ctx, m.No); e != nil {
		t.Fatal(e)
	}
	consumer := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	for i := 1; i >= 0; i-- {
		x := ns[i]
		n := domain.Notice{Event: x.Event, Payment: x.Payment, Trade: x.Trade, Order: x.Order, Env: x.Environment, Merchant: domain.Merchant, App: domain.App, Currency: "CNY", Amount: x.Amount, Status: x.Status, At: contract.Timestamp{Time: x.OccurredAt}}
		if e = s.Store.Callback(ctx, n); e != nil {
			t.Fatal(e)
		}
		var id string
		if e = p.db.Get(&id, "SELECT event_id FROM outbox_events WHERE event_type='PaymentSucceeded' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.channel_trade_no'))=?", x.Trade); e != nil {
			t.Fatal(e)
		}
		rec, e := outbox.Read(ctx, p.db.DB, 5*time.Second, id)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			p.exec(t, "UPDATE order_main SET payable_amount=payable_amount+1")
		}
		if e = consumer.Consume(ctx, rec.Envelope); e != nil {
			t.Fatal(e)
		}
		invCount(t, p.riskFixture, "order_main WHERE status='PENDING_PAYMENT'", 1)
	}
	invCount(t, p.riskFixture, "payment_trade", 2)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 2)
	invCount(t, p.riskFixture, "order_payment_review WHERE reason='NON_WINNER'", 1)
	invCount(t, p.riskFixture, "order_payment_review WHERE reason='AMOUNT_MISMATCH'", 1)
}

func TestCallbackRetryLimit(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	for _, status := range []int{503, 401} {
		no := payable(t, o, fmt.Sprint(status))
		m, _, err := s.Create(ctx, 1, no, "pay")
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "test"}, m.No, "control", mock.Scenario{Kind: "FAILURE", Reason: "retry"})
		if err != nil {
			t.Fatal(err)
		}
		var sends atomic.Int32
		response := status
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sends.Add(1); w.WriteHeader(response) }))
		defer srv.Close()
		d := mock.Delivery{Channel: ch, Origin: srv.URL, Key: testKey}
		delays := []int{5, 15, 30, 60, 120, 0}
		if status == 401 {
			delays = []int{0}
		}
		for i, delay := range delays {
			before := time.Now().UTC()
			if ok, err := d.Once(ctx); err != nil || !ok {
				t.Fatal(ok, err)
			}
			var next time.Time
			if err = p.db.Get(&next, "SELECT next_at FROM payment_mock_delivery WHERE payment_no=?", m.No); err != nil {
				t.Fatal(err)
			}
			if next.Before(before.Add(time.Duration(delay)*time.Second-time.Millisecond)) || next.After(time.Now().UTC().Add(time.Duration(delay)*time.Second)) {
				t.Fatal(i, next)
			}
			if delay > 0 {
				p.exec(t, "UPDATE payment_mock_delivery SET next_at=UTC_TIMESTAMP(3) WHERE status='PENDING'")
			}
		}
		if ok, err := d.Once(ctx); err != nil || ok || int(sends.Load()) != len(delays) {
			t.Fatal(ok, err, sends.Load())
		}
	}
	invCount(t, p.riskFixture, "payment_mock_delivery WHERE status='FAILED'", 2)
	invCount(t, p.riskFixture, "payment_order WHERE status='PROCESSING'", 2)
}

func TestCallbackQueryRace(t *testing.T) {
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
	r, ok, err := s.Store.Claim(ctx, m.No, false)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	fact, err := ch.Query(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	errs := cartRace(6, func(i int) error {
		if i == 0 {
			_, _, e := s.Store.Apply(ctx, r, fact)
			return e
		}
		return s.Store.Callback(ctx, n)
	})
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "payment_callback_log", 1)
	invCount(t, p.riskFixture, "payment_trade", 1)
	invCount(t, p.riskFixture, "payment_attempt WHERE status='SUCCEEDED'", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 1)
}
