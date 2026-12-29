//go:build integration

package integration

import (
	"context"
	"errors"
	"ordersys/internal/modules/level"
	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	pay "ordersys/internal/modules/payment/application"
	paydb "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	point "ordersys/internal/modules/point/api"
	app "ordersys/internal/modules/point/application"
	db "ordersys/internal/modules/point/infrastructure"
	risk "ordersys/internal/modules/risk/api"
	"testing"
	"time"
)

type lostFreeze struct{ point.Assets }

func (l lostFreeze) Freeze(ctx context.Context, u uint64, no string, n int64) (point.Reservation, error) {
	if _, e := l.Assets.Freeze(ctx, u, no, n); e != nil {
		return point.Reservation{}, e
	}
	return point.Reservation{}, context.DeadlineExceeded
}
func TestPointOrder(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetupWithAuthTimeout(t, 45*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	asset := app.Service{Store: db.Store{DB: p.db.DB}, Timeout: 15 * time.Second}
	o.Points = asset
	p.exec(t, "UPDATE product_sku SET sale_price=100 WHERE id=1")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	submit := func(k string) (od.Summary, int, error) {
		r := od.Request{Address: 1, Points: 1, Items: []od.Buy{{SKU: 1, Quantity: 5}}}
		q, e := o.Preview(ctx, 1, r)
		must(e)
		if q.Payable != 400 || q.Points != 100 {
			t.Fatal(q)
		}
		r.Quote = q.ID
		r.Type = "NORMAL"
		return o.Submit(ctx, risk.Input{IP: "192.0.2.65", UserID: 1, RequestID: k}, k, r)
	}
	before, e := o.Inventory.GetStock(ctx, 1)
	must(e)
	if _, code, e := submit("short"); code != 409 || e == nil || e.Error() != "POINT_INSUFFICIENT" {
		t.Fatal(code, e)
	}
	after, e := o.Inventory.GetStock(ctx, 1)
	must(e)
	if before.Available != after.Available {
		t.Fatal(before, after)
	}
	_, e = asset.Grant(ctx, point.Request{User: 1, Kind: "LOTTERY_REWARD", Source: "reward", Key: "reward", Description: "奖励", Points: 3})
	must(e)
	o.Points = lostFreeze{asset}
	m, code, e := submit("lost")
	must(e)
	if code != 202 {
		t.Fatal(m)
	}
	o.Points = asset
	m, e = o.Resume(ctx, m.No, "resume")
	must(e)
	if m.Status != "PENDING_PAYMENT" {
		t.Fatal(m)
	}
	_, _, e = o.Cancel(ctx, 1, m.No, submitKey, "", "cancel")
	must(e)
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	must(closer.Finish(ctx, m.No, "close"))
	a, e := asset.Account(ctx, 1)
	must(e)
	if a.Available != 3 || a.Frozen != 0 {
		t.Fatal(a)
	}
	m, _, e = submit("pay")
	must(e)
	v, _, e := s.Create(ctx, 1, m.No, "p")
	must(e)
	_, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "pay"}, v.No, "success", mock.Scenario{Kind: "SUCCESS", Reason: "fixture"})
	must(e)
	_, e = s.Verify(ctx, v.No)
	must(e)
	c := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	msg := closeEvent(t, p, m.No, "PaymentSucceeded")
	must(c.Consume(ctx, msg))
	must(c.Consume(ctx, msg))
	var id uint64
	must(p.db.GetContext(ctx, &id, "SELECT i.id FROM order_item i JOIN order_main o ON i.order_id=o.id WHERE o.order_no=?", m.No))
	r := order.RefundService{Store: o.Store, Payment: s.Store}
	req := od.Apply{Type: "PARTIAL", Reason: "fixture", Items: []od.RefundLine{{ID: id, Qty: 1}}}
	x, _, e := r.Apply(ctx, 1, m.No, "first", "trace", req)
	must(e)
	if x.Amount != 0 || x.Points != 1 {
		t.Fatal(x)
	}
	x, _, e = r.Review(ctx, actorRefund("approve"), x.No, "approve", order.Decision{Reason: "approve"})
	must(e)
	if !x.Pending || x.Status != "SUCCEEDED" {
		t.Fatal(x)
	}
	invCount(t, p.riskFixture, "payment_refund", 0)
	must(o.PostPoints(ctx, x.No, true))
	must(o.PostPoints(ctx, x.No, true))
	must(o.PostPoints(ctx, m.No, false))
	a, e = asset.Account(ctx, 1)
	must(e)
	if a.Available != 3 || a.Frozen != 0 || a.Spent != 1 {
		t.Fatal(a)
	}
	if _, e = asset.Release(ctx, "absent"); !errors.Is(e, point.ErrMissing) {
		t.Fatal(e)
	}
	y, _, e := r.Apply(ctx, 1, m.No, "second", "trace", od.Apply{Type: "FULL", Reason: "fixture"})
	must(e)
	levels := level.Service{DB: p.db.DB, Timeout: 15 * time.Second}
	verify := func(cents uint64) {
		t.Helper()
		ok, e := levels.Deliver(ctx, o.Store)
		must(e)
		if !ok {
			t.Fatal("missing contribution")
		}
		snap, e := levels.Current(ctx, 1)
		must(e)
		if snap.Amount != cents || snap.Points != cents/100 {
			t.Fatal(snap)
		}
	}
	verify(400)
	if y.Amount != 400 || y.Points != 0 {
		t.Fatal(y)
	}
	_, _, e = r.Review(ctx, actorRefund("cash"), y.No, "approve", order.Decision{Reason: "approve"})
	must(e)
	must(r.Sync(ctx, y.No))
	worker := paydb.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	runRefund(t, p, worker)
	_, _, e = ch.TriggerRefund(ctx, actorRefund("success-refund"), y.No, mock.Scenario{Kind: "SUCCESS", Reason: "test"})
	must(e)
	_, e = worker.Manual(ctx, actorRefund("query"), y.No, "query", "test")
	must(e)
	must(r.Sync(ctx, y.No))
	must(r.Sync(ctx, y.No))
	verify(0)
	invCount(t, p.riskFixture, "order_main WHERE status='REFUNDED' AND refunded_amount=400 AND points_consumed=1", 1)
	invCount(t, p.riskFixture, "level_contribution_ledger", 2)
	invCount(t, p.riskFixture, "point_ledger WHERE source_type='ORDER_REFUND'", 1)
}
