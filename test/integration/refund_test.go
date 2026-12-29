//go:build integration

package integration

import (
	"context"
	"encoding/json"

	"fmt"
	"net/http/httptest"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"os"
	"strings"
	"testing"
	"time"

	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	orderhttp "ordersys/internal/modules/order/transport/http"
	pay "ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	paymenthttp "ordersys/internal/modules/payment/transport/http"
	risk "ordersys/internal/modules/risk/api"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/outbox"
)

func refundPaid(t *testing.T, p *catalog, o order.Service, s pay.Service, ch mock.Channel) (string, uint64) {
	ctx := context.Background()
	r := od.Request{Address: 1, Items: []od.Buy{{SKU: 1, Quantity: 3}}}
	q, e := o.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Type = "NORMAL"
	r.Quote = q.ID
	m, _, e := o.Submit(ctx, risk.Input{IP: "192.0.2.65", UserID: 1, RequestID: "refund"}, "order", r)
	if e != nil {
		t.Fatal(e)
	}
	v, _, e := s.Create(ctx, 1, m.No, "p")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "pay"}, v.No, "success", mock.Scenario{Kind: "SUCCESS", Reason: "fixture"}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Verify(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	c := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	if e = c.Consume(ctx, closeEvent(t, p, m.No, "PaymentSucceeded")); e != nil {
		t.Fatal(e)
	}
	if e = invService(t, p.riskFixture).ConsumePaid(ctx, closeEvent(t, p, m.No, "OrderPaid")); e != nil {
		t.Fatal(e)
	}
	var id uint64
	if e = p.db.Get(&id, "SELECT id FROM order_item"); e != nil {
		t.Fatal(e)
	}
	return m.No, id
}
func TestRefundHTTP(t *testing.T) {
	p, f, o, s, ch, token := paymentSetup(t)
	ctx := context.Background()
	other, _ := addressOwner(t, f, "buyer002")
	no, item := refundPaid(t, p, o, s, ch)
	a, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	var root, operator string
	for i, name := range []string{"root_admin", "audit_admin"} {
		cr := ad.Credentials{Account: name, Password: "strong-password-123"}
		change := ad.Change{Operation: "bootstrap", Credentials: cr}
		if i == 1 {
			change.Operation = "create"
			change.Roles = []string{"AUDITOR"}
		}
		if _, e = a.Manage(ctx, root, change); e != nil {
			t.Fatal(e)
		}
		v, e := a.Login(ctx, cr, ad.Meta{RequestID: "pay-login", IP: "192.0.2.9"})
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			root = v.AccessToken
		} else {
			operator = v.AccessToken
		}
	}

	orders := order.RefundService{Store: o.Store, Payment: s.Store}
	worker := db.RefundWorker{Store: s.Store, Provider: ch, Log: p.log}
	u, g := userhttp.Authenticated(f.router, f.service), adminhttp.Authenticated(f.router, a)
	orderhttp.RegisterRefunds(u, g, orders, a, worker)
	paymenthttp.Register(u, g, s, a, ch)
	secret := strings.Repeat("T", 32)
	paymenthttp.Callback(f.router, s.Store, secret)
	server := httptest.NewServer(f.router)
	defer server.Close()
	deliver := mock.Delivery{Channel: ch, Origin: server.URL, Key: secret}
	wire := map[string]json.RawMessage{}
	call := func(auth, path, body string, key, want int) order.Refund {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		r.Header.Set("Idempotency-Key", fmt.Sprintf("12345678-1234-4234-8234-%012d", key))
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %d want %d: %s", path, w.Code, want, w.Body.String())
		}
		wire[fmt.Sprintf("%s %s %d", method, path, want)] = w.Body.Bytes()
		var out struct{ Data order.Refund }
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		if auth == token && strings.Contains(w.Body.String(), "private") {
			t.Fatal("remark exposed")
		}
		return out.Data
	}
	path := "/api/v1/orders/" + no + "/refunds"
	full := `{"refund_type":"FULL","reason":"return"}`
	partial := fmt.Sprintf(`{"refund_type":"PARTIAL","reason":"return","items":[{"order_item_id":"%d","quantity":1}]}`, item)
	call(other, path, full, 1, 404)
	call("", path, full, 1, 401)
	for _, b := range []string{strings.Replace(full, "{", `{"amount":1,`, 1), strings.Replace(full, "{", `{"items":[],`, 1), strings.Replace(partial, "quantity", "amount", 1)} {
		call(token, path, b, 1, 400)
	}
	call(token, path, strings.Replace(partial, ":1}", ":4}", 1), 1, 422)
	first := call(token, path, partial, 1, 202)
	if first.Status != "PENDING_REVIEW" || first.Amount == 0 {
		t.Fatal(first)
	}
	call(token, path, full, 1, 409)
	call(token, path, full, 2, 409)
	invCount(t, p.riskFixture, "payment_refund", 0)
	base := "/admin/api/v1/refunds/"
	reject := `{"reject_reason_code":"OTHER","reject_reason":"more details","internal_remark":"private"}`
	reason := `{"reason":"reviewed"}`
	call(operator, base+first.No+"/reject", reject, 1, 403)
	call("", base+first.No+"/approve", reason, 1, 401)
	call(operator, base+first.No+"/approve", reason, 1, 403)
	call(root, base+first.No+"/reject", reject, 1, 200)
	call(root, base+first.No+"/approve", reason, 2, 409)
	call(root, "/admin/api/v1/refunds", "", 0, 200)
	if v := call(token, path, partial, 1, 200); v.Status != "REJECTED" || v.Code != "OTHER" {
		t.Fatal(v)
	}
	call(other, "/api/v1/refunds/"+first.No, "", 0, 404)
	p.exec(t, "UPDATE product_sku SET sale_price=99999 WHERE id=1")
	before, e := o.Inventory.GetStock(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	for i, b := range []string{partial, full} {
		r := call(token, path, b, 2+i, 202)
		if r.Amount != first.Amount*uint64(i+1) {
			t.Fatal(r)
		}
		approve := base + r.No + "/approve"
		call(root, approve, reason, 2, 202)
		call(root, approve, reason, 2, 200)
		call(root, approve, reason, 3, 409)
		for j := 0; j < 2; j++ {
			if e = orders.Sync(ctx, r.No); e != nil {
				t.Fatal(e)
			}
		}
		if ok, e := worker.Once(ctx); !ok || e != nil {
			t.Fatal(ok, e)
		}
		call(operator, base+r.No+"/query", reason, 6, 403)
		call(root, base+r.No+"/query", reason, 6, 202)
		call(root, base+r.No+"/query", reason, 6, 200)
		call(root, base+r.No+"/retry", reason, 7, 409)
		scenario := []string{"OUT_OF_ORDER", "DUPLICATE"}[i]
		trigger := "/admin/api/v1/mock/refunds/" + r.No + "/trigger"
		body := fmt.Sprintf(`{"scenario":"%s","reason":"test"}`, scenario)
		call(operator, trigger, body, 1, 403)
		call(root, trigger, body, 1, 202)
		call(root, trigger, body, 1, 200)
		var raw []byte
		if e = p.db.Get(&raw, "SELECT notice FROM payment_refund_delivery WHERE status='PENDING' AND position_no=0"); e != nil {
			t.Fatal(e)
		}
		var n domain.Notice
		if e = json.Unmarshal(raw, &n); e != nil {
			t.Fatal(e)
		}
		wire["notice"] = raw
		notify := func(x domain.Notice, key string, want int) {
			t.Helper()
			b := mustJSON(t, x)
			stamp := domain.Now().Format("2006-01-02T15:04:05.000Z")
			req := httptest.NewRequest("POST", domain.RefundPath, strings.NewReader(string(b)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Mock-Timestamp", stamp)
			req.Header.Set("X-Mock-Signature", domain.SignPath(key, stamp, domain.RefundPath, b))
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatal(w.Code, w.Body.String())
			}
			wire[fmt.Sprintf("POST %s %d", domain.RefundPath, want)] = w.Body.Bytes()
		}
		notify(n, "bad", 401)
		bad := n
		bad.Merchant = "other"
		notify(bad, secret, 409)
		bad = n
		bad.ChannelRefund = "wrong"
		notify(bad, secret, 409)
		bad = n
		bad.Amount++
		notify(bad, secret, 409)
		if i == 0 {
			p.exec(t, "CREATE TRIGGER refund_fault BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test'")
			notify(n, secret, 503)
			invCount(t, p.riskFixture, "payment_callback_log WHERE callback_kind='REFUND'", 0)
			p.exec(t, "DROP TRIGGER refund_fault")
		}
		for j := 0; j < 2; j++ {
			if ok, e := deliver.RefundOnce(ctx); !ok || e != nil {
				t.Fatal(ok, e)
			}
		}
		notify(n, secret, 200)
		bad = n
		bad.Status = "FAILED"
		notify(bad, secret, 409)
		invCount(t, p.riskFixture, "payment_refund_delivery WHERE status='DELIVERED'", (i+1)*2)
		ev := closeEvent(t, p, no, "RefundSucceeded")
		wire["event"] = mustJSON(t, ev)
		for _, e := range cartRace(3, func(j int) error {
			if j == 0 {
				return orders.Sync(ctx, r.No)
			}
			return orders.Consume(ctx, ev)
		}) {
			if e != nil {
				t.Fatal(e)
			}
		}
		if v := call(token, "/api/v1/refunds/"+r.No, "", 0, 200); v.Status != "SUCCEEDED" {
			t.Fatal(v)
		}
		invCount(t, p.riskFixture, "order_main WHERE status='"+[]string{"PARTIALLY_REFUNDED", "REFUNDED"}[i]+"'", 1)
	}
	call(token, path, "", 0, 200)
	invCount(t, p.riskFixture, "order_main WHERE refunded_amount=paid_amount AND refunding_amount=0", 1)
	invCount(t, p.riskFixture, "order_item WHERE refunded_qty=3 AND refunding_qty=0", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='RefundSucceeded'", 2)
	after, e := o.Inventory.GetStock(ctx, 1)
	if e != nil || after != before || after.Sold != 3 {
		t.Fatal(after, e)
	}
	var ids []string
	if e = p.db.Select(&ids, "SELECT event_id FROM outbox_events WHERE event_type='AdminOperationRecorded' AND aggregate_type='RefundOperation'"); e != nil || len(ids) != 7 {
		t.Fatal(ids, e)
	}
	for _, id := range ids {
		rec, e := outbox.Read(ctx, p.db.DB, time.Second, id)
		if e != nil {
			t.Fatal(e)
		}
		wire["audit "+id] = mustJSON(t, rec.Envelope)
	}
	if dest := os.Getenv("ORDERSYS_REFUND_FIXTURES"); dest != "" {
		if e = os.WriteFile(dest, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}
