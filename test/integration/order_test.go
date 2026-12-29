//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"net/http/httptest"
	cart "ordersys/internal/modules/cart/application"
	cartdb "ordersys/internal/modules/cart/infrastructure"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/application"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	orderhttp "ordersys/internal/modules/order/transport/http"
	riskmod "ordersys/internal/modules/risk"
	risk "ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/user"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"os"
	"strings"
	"testing"
	"time"
)

type lostReserve struct {
	inv.Service
	commit bool
}

func (l lostReserve) Reserve(ctx context.Context, r inv.ReserveRequest) (inv.Reservation, error) {
	if l.commit {
		if _, e := l.Service.Reserve(ctx, r); e != nil {
			return inv.Reservation{}, e
		}
	}
	return inv.Reservation{}, context.DeadlineExceeded
}
func orderSetup(t *testing.T) (*catalog, *userFixture, order.Service, string) {
	return orderSetupWithAuthTimeout(t, 10*time.Second)
}
func orderSetupWithAuthTimeout(t *testing.T, authTimeout time.Duration) (*catalog, *userFixture, order.Service, string) {
	p, c := cartStore(t)
	ctx := context.Background()
	key := []byte(strings.Repeat("u", 32))
	u, e := user.New(ctx, p.db.DB, key, p.svc, authTimeout)
	if e != nil {
		t.Fatal(e)
	}
	f := &userFixture{p.riskFixture, u, gin.New(), key}
	ip, _ := clientip.New(nil)
	userhttp.Register(f.router, u, ip)
	token, _ := addressOwner(t, f, "buyer001")
	if w := f.request("POST", addresses, addressBody, token); w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	stock := invService(t, p.riskFixture)
	if _, e = adjust(stock, "init", change(1, 50), change(2, 10)); e != nil {
		t.Fatal(e)
	}
	s := order.Service{Recovery: order.Recovery{Store: db.Store{DB: p.db.DB, Timeout: 10 * time.Second}, Inventory: stock, Cart: cartdb.Store{DB: p.db.DB}}, Users: u, Products: p.service, Carts: c, Risks: p.svc}
	if e = s.Check(ctx); e != nil {
		t.Fatal(e)
	}
	return p, f, s, token
}

const buy = `{"address_id":"1","items":[{"sku_id":"1","quantity":2}]}`
const submitKey = "12345678-1234-4234-8234-123456789abc"

func TestOrderHTTP(t *testing.T) {
	p, f, s, token := orderSetup(t)
	other, _ := addressOwner(t, f, "buyer002")
	ip, _ := clientip.New(nil)
	orderhttp.Register(userhttp.Authenticated(f.router, f.service), s, ip)
	wire := map[string]json.RawMessage{}
	call := func(auth, path, body, key string, want int) json.RawMessage {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:234"
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d expected %d %s", path, w.Code, want, w.Body.String())
		}
		var v struct {
			Data    json.RawMessage
			Code    string
			Details struct {
				Quote json.RawMessage
				Order string `json:"order_no"`
			}
		}
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		wire[fmt.Sprintf("%s %s %d %s", method, path, want, v.Code)] = w.Body.Bytes()
		if v.Code == "PRICE_INCREASED" {
			return v.Details.Quote
		}
		if v.Code == "INVENTORY_INSUFFICIENT" && v.Details.Order == "" {
			t.Fatal("no failed anchor")
		}
		return v.Data
	}
	const preview = "cart/checkout-preview"
	call("", preview, buy, "", 401)
	call(other, preview, buy, "", 404)
	for _, body := range []string{strings.Replace(buy, "{", `{"price":1,`, 1), strings.Replace(buy, "{", `{"points_to_use":-1,`, 1), strings.Replace(buy, "]", `,{"sku_id":"1","quantity":1}]`, 1)} {
		call(token, preview, body, "", 400)
	}
	var q domain.Quote
	parse := func(b []byte) {
		if e := json.Unmarshal(b, &q); e != nil || q.ID == "" {
			t.Fatal(e, string(b))
		}
	}
	parse(call(token, preview, buy, "", 200))
	if q.Payable != 2 || time.Until(q.Expires.Time) < 14*time.Minute {
		t.Fatal(q)
	}
	invCount(t, p.riskFixture, "order_main", 0)
	invCount(t, p.riskFixture, "inventory_reservation", 0)
	submit := func() string { return strings.Replace(buy, "{", `{"order_type":"NORMAL","quote_id":"`+q.ID+`",`, 1) }
	call(token, "orders", submit(), "", 400)
	p.exec(t, "UPDATE product_sku SET sale_price=5 WHERE id=1")
	parse(call(token, "orders", submit(), submitKey, 409))
	if q.Payable != 10 {
		t.Fatal(q)
	}
	invCount(t, p.riskFixture, "order_main", 0)
	p.exec(t, "UPDATE product_sku SET sale_price=3 WHERE id=1")
	var m domain.Summary
	if e := json.Unmarshal(call(token, "orders", submit(), submitKey, 201), &m); e != nil || m.Payable != 6 || m.Status != "PENDING_PAYMENT" || m.Deadline == nil || time.Until(m.Deadline.Time) < 29*time.Minute {
		t.Fatal(e, m)
	}
	path := "orders/" + m.No
	call(other, path, "", "", 404)
	call(other, path+"/status", "", "", 404)
	call(token, "orders?page=0", "", "", 400)
	call(token, "orders?status=PENDING_PAYMENT", "", "", 200)
	call(token, path+"/status", "", "", 200)
	call(token, "orders", strings.Replace(submit(), ":2", ":3", 1), submitKey, 409)
	call(token, "orders", submit(), strings.Replace(submitKey, "abc", "aaa", 1), 409)
	p.exec(t, "UPDATE order_quote SET expires_at=issued_at")
	call(token, "orders", submit(), submitKey, 200)
	p.exec(t, "INSERT INTO risk_blacklist(subject_type,subject_value,starts_at) VALUES('USER','1',UTC_TIMESTAMP(3))")
	key2 := strings.Replace(submitKey, "abc", "bbb", 1)
	call(token, "orders", submit(), key2, 403)
	call(token, "orders", submit(), submitKey, 200)
	p.exec(t, "DELETE FROM risk_blacklist")
	p.exec(t, "RENAME TABLE risk_blacklist TO risk_unavailable")
	call(token, "orders", submit(), key2, 503)
	p.exec(t, "RENAME TABLE risk_unavailable TO risk_blacklist")
	original := submit()
	parse(call(token, preview, strings.Replace(buy, `"1","quantity"`, `"3","quantity"`, 1), "", 200))
	short := strings.Replace(submit(), `"1","quantity"`, `"3","quantity"`, 1)
	call(token, "orders", short, key2, 409)
	call(token, "orders", short, key2, 409)
	parse(call(token, preview, buy, "", 200))
	p.exec(t, "CREATE TRIGGER order_pause BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
	call(token, "orders", submit(), strings.Replace(key2, "bbb", "ccc", 1), 202)
	p.exec(t, "DROP TRIGGER order_pause")
	for i := 0; i < 5; i++ {
		call(token, "orders", original, strings.Replace(key2, "bbb", "ddd", 1), 409)
	}
	call(token, "orders", original, strings.Replace(key2, "bbb", "ddd", 1), 429)
	call(token, "orders", original, submitKey, 200)
	p.exec(t, "UPDATE product_spu SET product_name='changed',status='OFF_SHELF'")
	call(token, preview, buy, "", 422)
	w := f.request("DELETE", addresses+"/1", "", token)
	if w.Code != 200 && w.Code != 204 {
		t.Fatal(w.Body.String())
	}
	var d domain.Detail
	if e := json.Unmarshal(call(token, path, "", "", 200), &d); e != nil || len(d.Items) != 1 || d.Items[0].Product != "demo" || d.Address.Recipient != "张三" {
		t.Fatal(e, d)
	}
	invCount(t, p.riskFixture, "order_status_log", 5)
	invCount(t, p.riskFixture, "inventory_reservation", 2)
	var id string
	if e := p.db.Get(&id, "SELECT event_id FROM outbox_events WHERE event_type='OrderCreated'"); e != nil {
		t.Fatal(e)
	}
	rec, e := outbox.Read(context.Background(), p.db.DB, time.Second, id)
	if e != nil {
		t.Fatal(e)
	}
	wire["OrderCreated"] = mustJSON(t, rec.Envelope)
	if path := os.Getenv("ORDERSYS_ORDER_FIXTURES"); path != "" {
		if e = os.WriteFile(path, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestOrderRecovery(t *testing.T) {
	p, _, s, _ := orderSetup(t)
	ctx := context.Background()
	in := risk.Input{UserID: 1, IP: "192.0.2.20", RequestID: "order-test"}
	preview := func(id uint64) domain.Request {
		r := domain.Request{Address: 1, Items: []domain.Buy{{SKU: id, Quantity: 1}}}
		q, e := s.Preview(ctx, 1, r)
		if e != nil {
			t.Fatal(e)
		}
		r.Quote = q.ID
		r.Type = "NORMAL"
		return r
	}
	for i, commit := range []bool{false, true} {
		r := preview(1)
		bad := s
		bad.Inventory = lostReserve{s.Inventory, commit}
		m, status, e := bad.Submit(ctx, in, fmt.Sprint(i), r)
		if status != 202 || e != nil || m.No == "" {
			t.Fatal(m, status, e)
		}
		v, e := s.Detail(ctx, 1, m.No, true)
		if e != nil || v.(domain.State).Status != "CREATING" {
			t.Fatal(v, e)
		}
		invCount(t, p.riskFixture, "worker_tasks WHERE biz_key='"+m.No+"' AND task_type='order.create.recover'", 1)
		p.exec(t, "UPDATE worker_tasks SET next_run_at=UTC_TIMESTAMP(3) WHERE biz_key='"+m.No+"'")
		store := tasks.Store{DB: p.db.DB, Timeout: 5 * time.Second}
		task, err := store.ClaimOne(ctx, db.Recover, "test-order", time.Minute)
		if err != nil || task == nil || task.BizKey != m.No {
			t.Fatal(task, err)
		}
		h := s.Registrations()[0].Handler
		if err = h(ctx, *task); err != nil {
			t.Fatal(err)
		}
		if err = store.Finish(ctx, *task, true, false, time.Millisecond, ""); err != nil {
			t.Fatal(err)
		}
		for n := 0; n < 2; n++ {
			if e = h(ctx, tasks.Task{BizKey: m.No}); e != nil {
				t.Fatal(e)
			}
		}
		done, status, e := s.Submit(ctx, in, fmt.Sprint(i), r)
		if e != nil || done.No != m.No || status != 200 || done.Status != "PENDING_PAYMENT" {
			t.Fatal(done, status, e)
		}
	}
	invCount(t, p.riskFixture, "inventory_reservation", 2)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderCreated'", 2)
	r := preview(3)
	failed, st, e := s.Submit(ctx, in, "short", r)
	if st != 409 || e == nil || failed.Failure != "INVENTORY_INSUFFICIENT" {
		t.Fatal(failed, st, e)
	}
	again, _, e := s.Submit(ctx, in, "short", r)
	if e == nil || again.No != failed.No {
		t.Fatal(again, e)
	}
	r = preview(1)
	p.exec(t, "UPDATE order_quote SET expires_at=issued_at")
	if _, _, e = s.Submit(ctx, in, "expired", r); e == nil || e.Error() != "QUOTE_EXPIRED" {
		t.Fatal(e)
	}
	r = preview(2)
	p.exec(t, "CREATE TRIGGER order_fault BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='crash'")
	m, status, e := s.Submit(ctx, in, "crash", r)
	if e != nil || status != 202 {
		t.Fatal(m, e)
	}
	p.exec(t, "DROP TRIGGER order_fault")
	invCount(t, p.riskFixture, "order_main WHERE status='CREATING'", 1)
	if _, e = s.Resume(ctx, m.No, ""); e != nil {
		t.Fatal(e)
	}
	r = preview(2)
	errs := cartRace(4, func(i int) error { _, _, err := s.Submit(ctx, in, fmt.Sprint("race", i), r); return err })
	wins := 0
	for _, e = range errs {
		if e == nil {
			wins++
		} else if e.Error() != "QUOTE_USED" {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	invCount(t, p.riskFixture, "order_main", 5)
}
func TestOrderCart(t *testing.T) {
	p, _, s, _ := orderSetup(t)
	ctx := context.Background()
	c := s.Carts.(*cart.Service)
	for _, id := range []uint64{1, 2} {
		if _, e := c.Add(ctx, 1, id, 1); e != nil {
			t.Fatal(e)
		}
	}
	selected := false
	if _, e := c.Patch(ctx, 1, 1, nil, &selected); e != nil {
		t.Fatal(e)
	}
	r := domain.Request{Address: 1, Cart: []string{"2", "1"}}
	q, e := s.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Type = "NORMAL"
	r.Quote = q.ID
	in := risk.Input{UserID: 1, RequestID: "cart-test", IP: "192.0.2.45"}
	selected = true
	if _, e = c.Patch(ctx, 1, 1, nil, &selected); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Submit(ctx, in, "before", r); e == nil || e.Error() != "QUOTE_MISMATCH" {
		t.Fatal(e)
	}
	q, e = s.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Quote = q.ID
	m, st, e := s.Submit(ctx, in, "after", r)
	if e != nil || st != 201 {
		t.Fatal(m, st, e)
	}
	invCount(t, p.riskFixture, "worker_tasks WHERE task_type='order.cart.cleanup'", 1)
	for _, v := range []bool{false, true} {
		if _, e = c.Patch(ctx, 1, 1, nil, &v); e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i < 2; i++ {
		if e = s.Registrations()[1].Handler(ctx, tasks.Task{BizKey: m.No}); e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "cart_item", 1)
	invCount(t, p.riskFixture, "cart_item WHERE id=1", 1)
}
func TestOrderRisk(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	in := input("ORDER_CREATE")
	in.UserID = 1
	in.Realm = "USER"
	for i := 0; i < 60; i++ {
		in.UserID = uint64(i/10 + 1)
		if d, e := f.svc.Check(ctx, in); e != nil || !d.Allowed() {
			t.Fatal(i, d, e)
		}
		if i == 9 {
			if d, e := f.svc.Check(ctx, in); e != nil || d.Code != "RATE_LIMITED" {
				t.Fatal(d, e)
			}
		}
	}
	in.UserID = 7
	if d, e := f.svc.Check(ctx, in); e != nil || d.Code != "RATE_LIMITED" {
		t.Fatal(d, e)
	}
	opts := *f.r.Options()
	opts.MaxRetries = -1
	broken := redis.NewClient(&opts)
	unavailable, err := riskmod.New(ctx, f.db.DB, broken, f.key, f.prefix, time.Second, f.log)
	if err != nil {
		t.Fatal(err)
	}
	if e := broken.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := unavailable.Check(ctx, in); !errors.Is(e, risk.Unavailable) {
		t.Fatal(e)
	}
}

func TestOrderAnchorAtomicity(t *testing.T) {
	p, _, s, _ := orderSetup(t)
	ctx := context.Background()
	r := domain.Request{Address: 1, Items: []domain.Buy{{SKU: 2, Quantity: 1}, {SKU: 1, Quantity: 1}}}
	q, e := s.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Type = "NORMAL"
	r.Quote = q.ID
	in := risk.Input{RequestID: "anchor", IP: "192.0.2.59", UserID: 1}
	p.exec(t, "CREATE TRIGGER task_fault BEFORE INSERT ON worker_tasks FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='task fault'")
	if _, _, e = s.Submit(ctx, in, submitKey, r); e == nil {
		t.Fatal("anchor task failure ignored")
	}
	for _, table := range []string{"order_main", "order_item", "order_status_log", "inventory_reservation"} {
		invCount(t, p.riskFixture, table, 0)
	}
	p.exec(t, "DROP TRIGGER task_fault")
	numbers := make([]string, 6)
	errs := cartRace(len(numbers), func(i int) error {
		req := r
		if i%2 == 0 {
			req.Items = []domain.Buy{r.Items[1], r.Items[0]}
		}
		m, _, err := s.Submit(ctx, in, submitKey, req)
		numbers[i] = m.No
		return err
	})
	for i, err := range errs {
		if err != nil || numbers[i] == "" || numbers[i] != numbers[0] {
			t.Fatal(i, err, numbers)
		}
	}
	invCount(t, p.riskFixture, "order_main WHERE status='PENDING_PAYMENT'", 1)
	invCount(t, p.riskFixture, "inventory_reservation", 1)
	invCount(t, p.riskFixture, "order_item", 2)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderCreated'", 1)
	for _, query := range []string{"UPDATE order_item SET sku_no=NULL", "UPDATE order_item SET spu_no=NULL", "INSERT INTO order_item(order_id,spu_id,sku_id,spu_no,sku_no,product_name_snapshot,sku_name_snapshot,unit_price,quantity,goods_amount,payable_amount) SELECT order_id,spu_id,99,NULL,sku_no,product_name_snapshot,sku_name_snapshot,unit_price,1,goods_amount,payable_amount FROM order_item LIMIT 1"} {
		if _, err := p.db.ExecContext(ctx, query); err == nil || !strings.Contains(err.Error(), "missing order item codes") {
			t.Fatal("missing normal item code guard", err)
		}
	}
	for _, query := range []string{"UPDATE order_item SET quantity=0", "INSERT INTO order_item(order_id,spu_id,sku_id,spu_no,sku_no,product_name_snapshot,sku_name_snapshot,unit_price,quantity,goods_amount,payable_amount) SELECT order_id,spu_id,3,spu_no,sku_no,product_name_snapshot,sku_name_snapshot,unit_price,0,goods_amount,payable_amount FROM order_item LIMIT 1"} {
		if _, err := p.db.ExecContext(ctx, query); err == nil || !strings.Contains(err.Error(), "chk_order_item_quantity") {
			t.Fatal("missing order quantity trigger", err)
		}
	}
}
