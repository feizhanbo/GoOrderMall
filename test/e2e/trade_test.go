//go:build integration

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"
)

const adminPath = "/admin/api/v1/"
const api = "/api/v1/"
const orders = api + "orders"

type obj map[string]any

func (s *suite) field(o obj, k string) string {
	s.Helper()
	v, ok := o[k].(string)
	if !ok || v == "" {
		s.Fatalf("missing or invalid response field %s", k)
	}
	return v
}

type result struct {
	Code   string `json:"code"`
	Data   obj    `json:"data"`
	status int
	err    error
	path   string
}

func (s *suite) call(token, method, path, key string, body obj) result {
	return s.send(s.client, token, method, path, key, body)
}
func (s *suite) send(client *http.Client, token, method, path, key string, body obj) result {
	r := result{path: path}
	data, e := json.Marshal(body)
	if e != nil {
		r.err = e
		return r
	}
	if body == nil {
		data = nil
	}
	req, e := http.NewRequestWithContext(s.ctx, method, s.cfg.Payment.CallbackURL+path, bytes.NewReader(data))
	if e != nil {
		r.err = e
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := client.Do(req)
	if e != nil {
		r.err = e
		return r
	}
	defer resp.Body.Close()
	r.status = resp.StatusCode
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	r.err = decoder.Decode(&r)
	return r
}

func (s *suite) expect(r result, want int) obj {
	s.Helper()
	if r.err != nil || r.status != want {
		s.Fatalf("%s got %d %s (%v), want %d", r.path, r.status, r.Code, r.err, want)
	}
	return r.Data
}

func (s *suite) key() string {
	v := secret(s.T)
	return fmt.Sprintf("%s-%s-4%s-8%s-%s", v[:8], v[8:12], v[12:15], v[15:18], v[18:30])
}

func (s *suite) post(token, path string, body obj, want int) obj {
	s.Helper()
	return s.expect(s.call(token, "POST", path, s.key(), body), want)
}

func TestTrade(t *testing.T) { runTrade(t, false) }
func runTrade(t *testing.T, pair bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	s := &suite{T: t, ctx: ctx, client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	t.Cleanup(s.client.CloseIdleConnections)
	s.setup()
	stop := s.workers(pair)
	b, e := os.ReadFile("../fixtures/trade.json")
	check(t, e)
	var f map[string]obj
	check(t, json.Unmarshal(b, &f))
	cat := s.field(s.post(s.root, adminPath+"categories", f["category"], 201), "category_id")
	f["product"]["category_id"] = cat
	product := s.field(s.post(s.root, adminPath+"products", f["product"], 201), "product_id")
	path := adminPath + "products/" + product
	a := s.field(s.post(s.root, path+"/skus", f["first"], 201), "sku_id")
	bID := s.field(s.post(s.root, path+"/skus", f["last"], 201), "sku_id")
	s.post(s.root, path+"/publish", obj{"reason": "publish"}, 200)
	adjust := obj{"adjustment_no": "E2E", "reason": "initial", "items": []obj{{"sku_id": a, "warehouse_code": "DEFAULT", "delta": 6}, {"sku_id": bID, "warehouse_code": "DEFAULT", "delta": 1}}}
	s.post(s.root, adminPath+"inventory/adjustments", adjust, 201)
	s.post(s.root, adminPath+"inventory/adjustments", adjust, 200)
	x, y := s.buyer("Alice_01", f["address"]), s.buyer("Bob_0002", f["address"])
	s.competition(x, y, a, bID)
	s.paid(x, y, a, stop, func() { stop = s.workers(pair) })
	s.cancelWhileUnknown(x, a)
	s.reconcile(a, bID)
	if pair {
		stop()
		s.replayTrade()
		s.reconcile(a, bID)
	}
}

type buyer struct{ token, address string }

func (s *suite) buyer(name string, address obj) buyer {
	c := obj{"account": name, "password": secret(s.T)[:16] + "Ab9"}
	s.post("", api+"auth/register", c, 201)
	token := s.field(s.post("", api+"auth/login", c, 200), "access_token")
	return buyer{token, s.field(s.post(token, api+"users/me/addresses", address, 201), "address_id")}
}

func line(id string, n int) obj { return obj{"sku_id": id, "quantity": n} }

func (s *suite) quote(user buyer, items ...obj) obj {
	body := obj{"address_id": user.address, "items": items}
	preview := s.post(user.token, api+"cart/checkout-preview", body, 200)
	body["quote_id"] = s.field(preview, "quote_id")
	body["order_type"] = "NORMAL"
	return body
}

func (s *suite) get(user buyer, path string, want int) obj {
	s.Helper()
	return s.expect(s.call(user.token, "GET", path, "", nil), want)
}

func (s *suite) until(user buyer, path, status string) obj {
	s.Helper()
	var data obj
	s.wait(path+" "+status, func() bool { data = s.get(user, path, 200); return data["status"] == status })
	return data
}

func (s *suite) count(query string, args ...any) int {
	s.Helper()
	var n int
	check(s.T, s.db.QueryRowContext(s.ctx, "SELECT COUNT(*) FROM "+query, args...).Scan(&n))
	return n
}

func (s *suite) stock(sku string, total, available, reserved, sold int) {
	s.Helper()
	if s.count("inventory_stock WHERE sku_id=? AND total_stock=? AND available_stock=? AND reserved_stock=? AND sold_stock=? AND seckill_locked_stock=0", sku, total, available, reserved, sold) != 1 || total != available+reserved+sold {
		s.Fatalf("stock mismatch SKU %s, expected total=%d available=%d reserved=%d sold=%d", sku, total, available, reserved, sold)
	}
}

// Release both HTTP clients together. Keep Fatal and assertions on the test goroutine.
func (s *suite) compete(users [2]buyer, path string, bodies [2]obj, success int) (buyer, obj) {
	s.Helper()
	start := make(chan struct{})
	var results [2]result
	var wg sync.WaitGroup
	for i := range users {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			<-start
			results[i] = s.call(users[i].token, "POST", path, key, bodies[i])
		}(i, s.key())
	}
	close(start)
	wg.Wait()
	i := 0
	if results[1].status == success {
		i = 1
	}
	winner := s.expect(results[i], success)
	s.expect(results[1-i], 409)
	want := "REFUND_IN_PROGRESS"
	if path == orders {
		want = "INVENTORY_INSUFFICIENT"
	}
	if results[1-i].Code != want {
		s.Fatal(results[1-i].Code)
	}
	return users[i], winner
}

func (s *suite) competition(x, y buyer, a, b string) {
	s.post(y.token, api+"cart/checkout-preview", obj{"address_id": x.address, "items": []obj{line(a, 1)}}, 404)
	bad := s.quote(x, line(a, 1), line(b, 2))
	fail := s.call(x.token, "POST", orders, s.key(), bad)
	s.expect(fail, 409)
	if fail.Code != "INVENTORY_INSUFFICIENT" || s.count("inventory_ledger") != 2 {
		s.Fatal("multi-SKU rollback", fail.Code)
	}
	s.stock(a, 6, 6, 0, 0)
	s.stock(b, 1, 1, 0, 0)
	u, data := s.compete([2]buyer{x, y}, orders, [2]obj{s.quote(x, line(b, 1)), s.quote(y, line(b, 1))}, 201)
	s.stock(b, 1, 0, 1, 0)
	path := orders + "/" + s.field(data, "order_no")
	key := s.key()
	s.expect(s.call(u.token, "POST", path+"/cancel", key, obj{}), 202)
	s.until(u, path, "CLOSED")
	s.expect(s.call(u.token, "POST", path+"/cancel", key, obj{}), 200)
	s.stock(b, 1, 1, 0, 0)
	s.Log("multi-SKU rollback, last unit and cancellation replay passed")
}

func (s *suite) order(u buyer, a string, n int) string {
	body := s.quote(u, line(a, n))
	key := s.key()
	create := func(want int) obj { return s.expect(s.call(u.token, "POST", orders, key, body), want) }
	first := create(201)
	if first["status"] != "PENDING_PAYMENT" || first["order_no"] != create(200)["order_no"] {
		s.Fatal("order replay")
	}
	return s.field(first, "order_no")
}

func (s *suite) payment(u buyer, no string) string {
	path := orders + "/" + no + "/payments"
	body := obj{"channel": "MOCK", "payment_method": "TEST"}
	p := s.field(s.post(u.token, path, body, 201), "payment_no")
	if s.field(s.post(u.token, path, body, 200), "payment_no") != p {
		s.Fatal("duplicate payment")
	}
	return p
}

func (s *suite) trigger(kind, no, scenario string) {
	s.post(s.root, adminPath+"mock/"+kind+"/"+no+"/trigger", obj{"scenario": scenario, "reason": "acceptance"}, 202)
}

func (s *suite) paid(x, y buyer, a string, stop, restart func()) {
	no := s.order(x, a, 3)
	path := orders + "/" + no
	s.get(y, path, 404)
	s.expect(s.call(s.root, "PATCH", adminPath+"skus/"+a, "", obj{"sale_price": 120, "reason": "new price"}), 200)
	order := s.get(x, path, 200)
	items, ok := order["items"].([]any)
	if !ok || len(items) != 1 {
		s.Fatal("expected one order item")
	}
	item, _ := items[0].(map[string]any)
	if item["quantity"] != json.Number("3") || item["unit_price"] != json.Number("100") || order["payable_amount"] != json.Number("300") || order["currency"] != "CNY" {
		s.Fatal("price snapshot")
	}
	p := s.payment(x, no)
	s.get(y, api+"payments/"+p, 404)
	s.trigger("payments", p, "UNKNOWN")
	s.until(x, api+"payments/"+p, "UNKNOWN")
	stop()
	s.stock(a, 6, 3, 3, 0)
	s.trigger("payments", p, "SUCCESS")
	if s.count("payment_mock_delivery WHERE status='PENDING'") != 1 {
		s.Fatal("missing durable callback")
	}
	start := time.Now()
	restart()
	paid := s.until(x, path, "PAID")
	if paid["paid_amount"] != json.Number("300") {
		s.Fatal("charged wrong amount")
	}
	s.wait("inventory confirmation", func() bool { return s.count("inventory_stock WHERE sku_id=? AND sold_stock=3", a) == 1 })
	s.stock(a, 6, 3, 0, 3)
	s.Logf("price snapshot, UNKNOWN and Worker restart through inventory confirmation %s", time.Since(start))
	refund := path + "/refunds"
	partial := obj{"refund_type": "PARTIAL", "reason": "return", "items": []obj{{"order_item_id": s.field(item, "order_item_id"), "quantity": 1}}}
	full := obj{"refund_type": "FULL", "reason": "return"}
	s.post(y.token, refund, full, 404)
	_, r := s.compete([2]buyer{x, x}, refund, [2]obj{partial, partial}, 202)
	for i, status := range []string{"PARTIALLY_REFUNDED", "REFUNDED"} {
		if i == 1 {
			r = s.post(x.token, refund, full, 202)
		}
		id := s.field(r, "refund_no")
		if r["amount"] != []json.Number{"100", "200"}[i] {
			s.Fatal("refund amount", r["amount"])
		}
		s.get(y, api+"refunds/"+id, 404)
		s.post(s.root, adminPath+"refunds/"+id+"/approve", obj{"reason": "accepted"}, 202)
		s.completeRefund(id)
		s.until(x, api+"refunds/"+id, "SUCCEEDED")
		data := s.until(x, path, status)
		if data["refunded_amount"] != []json.Number{"100", "300"}[i] || data["refunding_amount"] != json.Number("0") {
			s.Fatal("refund accounting")
		}
	}
	s.post(x.token, refund, full, 409)
	s.stock(a, 6, 3, 0, 3)
	s.Log("concurrent partial refund and full remainder passed")
}

func (s *suite) completeRefund(id string) {
	s.wait("refund submitted", func() bool { return s.count("payment_mock_refund WHERE refund_no=?", id) == 1 })
	s.trigger("refunds", id, "DUPLICATE")
	s.wait("refund successful", func() bool { return s.count("payment_refund WHERE refund_no=? AND status='SUCCEEDED'", id) == 1 })
}

func (s *suite) cancelWhileUnknown(x buyer, a string) {
	no := s.order(x, a, 1)
	p := s.payment(x, no)
	path := orders + "/" + no
	s.trigger("payments", p, "UNKNOWN")
	s.until(x, api+"payments/"+p, "UNKNOWN")
	s.post(x.token, path+"/cancel", obj{"reason": "cancel"}, 202)
	s.wait("payment close fence", func() bool { return s.count("payment_gate WHERE order_no=? AND closing=1", no) == 1 })
	if s.count("order_main WHERE order_no=? AND status='CLOSING' AND release_phase='NONE'", no) != 1 {
		s.Fatal("released uncertain payment")
	}
	s.stock(a, 6, 2, 1, 3)
	s.trigger("payments", p, "SUCCESS")
	s.until(x, path, "CLOSED")
	s.stock(a, 6, 3, 0, 3)
	var id string
	check(s.T, s.db.QueryRowContext(s.ctx, "SELECT refund_no FROM payment_refund WHERE order_no=? AND refund_amount=120", no).Scan(&id))
	s.completeRefund(id)
	s.wait("exception recovery", func() bool {
		return s.count("order_payment_exception WHERE order_no=? AND status='REFUND_SUCCEEDED'", no) == 1
	})
	s.Log("cancel accepted before late success, system refund passed")
}

func (s *suite) reconcile(a, b string) {
	s.wait("signed callback deliveries", func() bool {
		return s.count("payment_mock_delivery WHERE status='DELIVERED'") == 2 && s.count("payment_refund_delivery WHERE status='DELIVERED'") == 6
	})
	s.wait("Outbox published", func() bool { return s.count("outbox_events WHERE status<>'PUBLISHED'") == 0 })
	for event, n := range map[string]int{"OrderPaid": 1, "PaymentSucceeded": 2, "RefundSucceeded": 3} {
		s.wait(event+" consumed", func() bool { return s.count("inbox_events WHERE status='PROCESSED' AND event_type=?", event) == n })
	}
	if s.count("payment_trade t WHERE t.amount <> (SELECT COALESCE(SUM(r.refund_amount),0) FROM payment_refund r WHERE r.source_trade_id=t.id AND r.status='SUCCEEDED')") != 0 {
		s.Fatal("refund sum differs from charge")
	}
	if s.count("payment_refund") != 3 || s.count("payment_refund WHERE status='SUCCEEDED'") != 3 || s.count("payment_trade") != 2 || s.count("outbox_events WHERE event_type='OrderPaid'") != 1 {
		s.Fatal("payment/refund mismatch")
	}
	if s.count("inventory_reservation") != 3 || s.count("inventory_reservation WHERE status='RELEASED'") != 2 || s.count("inventory_reservation WHERE status='CONFIRMED'") != 1 || s.count("inventory_ledger") != 8 || s.count("inventory_ledger WHERE operation_type='CONFIRM' AND sold_after=sold_before+3") != 1 {
		s.Fatal("reservation or ledger mismatch")
	}
	s.stock(a, 6, 3, 0, 3)
	s.stock(b, 1, 1, 0, 0)
	s.Log("2 payments, 3 refunds, 8 ledger entries; available/reserved/sold A=3/0/3 B=1/0/0")
}
