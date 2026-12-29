//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	paymenthttp "ordersys/internal/modules/payment/transport/http"
)

// Commit the notification but lose every ACK. Neither redelivery nor a
// simultaneous provider lookup may produce a second movement of funds.
func TestRefundDelivery(t *testing.T) {
	p, f, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no, _ := refundPaid(t, p, o, s, ch)
	r := order.RefundService{Store: o.Store, Payment: s.Store}
	w := db.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	req := od.Apply{Reason: "test", Type: "FULL"}
	p.exec(t, "UPDATE order_main SET refund_deadline=UTC_TIMESTAMP(3)")
	if _, _, e := r.Apply(ctx, 1, no, "expired", "test", req); e == nil || e.Error() != "REFUND_EXPIRED" {
		t.Fatal(e)
	}
	p.exec(t, "UPDATE order_main SET refund_deadline=paid_at+INTERVAL 30 DAY")
	v, _, e := r.Apply(ctx, 1, no, "live", "test", req)
	if e != nil {
		t.Fatal(e)
	}
	p.exec(t, "CREATE TRIGGER audit_fault BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test'")
	approve := func() error {
		_, _, err := r.Review(ctx, actorRefund("review"), v.No, "approve", order.Decision{Reason: "approve"})
		return err
	}
	if e = approve(); e == nil {
		t.Fatal("uncommitted audit")
	}
	invCount(t, p.riskFixture, "refund_review", 0)
	invCount(t, p.riskFixture, "order_refund WHERE status='PENDING_REVIEW'", 1)
	p.exec(t, "DROP TRIGGER audit_fault")
	if e = approve(); e != nil {
		t.Fatal(e)
	}
	if e = r.Sync(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	runRefund(t, p, w)
	if _, _, e = ch.TriggerRefund(ctx, actorRefund("delay"), v.No, mock.Scenario{Kind: "DELAY", Reason: "test", Delay: 1}); e != nil {
		t.Fatal(e)
	}
	secret := strings.Repeat("D", 32)
	paymenthttp.Callback(f.router, s.Store, secret)
	lost := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Errorf("callback %d", rec.Code)
		}
		out.WriteHeader(503)
	}))
	defer lost.Close()
	d := mock.Delivery{Channel: ch, Origin: lost.URL, Key: secret}
	p.exec(t, "UPDATE payment_refund SET next_check_at=UTC_TIMESTAMP(3)")
	for i, seconds := range []int{5, 15, 30, 60, 120, 0} {
		p.exec(t, "UPDATE payment_refund_delivery SET next_at=UTC_TIMESTAMP(3)")
		if i == 0 {
			for _, err := range cartRace(2, func(j int) error {
				if j == 0 {
					_, err := w.Once(ctx)
					return err
				}
				_, err := d.RefundOnce(ctx)
				return err
			}) {
				if err != nil {
					t.Fatal(err)
				}
			}
		} else if ok, err := d.RefundOnce(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if seconds != 0 {
			invCount(t, p.riskFixture, fmt.Sprintf("payment_refund_delivery WHERE attempts=%d AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),next_at) BETWEEN %d AND %d", i+1, seconds-3, seconds), 1)
		}
	}
	invCount(t, p.riskFixture, "payment_refund_delivery WHERE attempts=6 AND status='FAILED'", 1)
	invCount(t, p.riskFixture, "payment_callback_log WHERE callback_kind='REFUND'", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='RefundSucceeded'", 1)
	invCount(t, p.riskFixture, "refund_attempt", 1)
	if e = r.Sync(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='REFUNDED' AND refunded_amount=paid_amount", 1)

}
