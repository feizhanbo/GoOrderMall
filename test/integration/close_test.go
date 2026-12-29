//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	orderhttp "ordersys/internal/modules/order/transport/http"
	pay "ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/modules/payment/mock"
	risk "ordersys/internal/modules/risk/api"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func closeEvent(t *testing.T, p *catalog, no, kind string) event.Envelope {
	t.Helper()
	var id string
	if e := p.db.Get(&id, "SELECT event_id FROM outbox_events WHERE event_type=? AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.order_no'))=? ORDER BY id DESC LIMIT 1", kind, no); e != nil {
		t.Fatal(e)
	}
	rec, e := outbox.Read(context.Background(), p.db.DB, 5*time.Second, id)
	if e != nil {
		t.Fatal(e)
	}
	return rec.Envelope
}

type lostRelease struct{ inv.Service }

func (l lostRelease) Release(ctx context.Context, no string) error {
	if e := l.Service.Release(ctx, no); e != nil {
		return e
	}
	return context.DeadlineExceeded
}
func TestCloseHTTP(t *testing.T) {
	p, f, o, s, _, token := paymentSetup(t)
	ctx := context.Background()
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	other, _ := addressOwner(t, f, "buyer002")
	no := payable(t, o, "close")
	m, _, e := s.Create(ctx, 1, no, "active")
	if e != nil {
		t.Fatal(e)
	}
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

	orderhttp.Register(userhttp.Authenticated(f.router, f.service), o, nil)
	orderhttp.RegisterAdmin(adminhttp.Authenticated(f.router, a), o.Recovery, a)
	wire := map[string]json.RawMessage{}
	call := func(auth, body string, want int) od.State {
		t.Helper()
		method, path := "POST", "/api/v1/orders/"+no+"/cancel"
		if body == "admin" {
			method, path = "GET", "/admin/api/v1/orders/"+no+"/exceptions"
			body = ""
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", submitKey)
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
		}
		var x struct{ Data od.State }
		if e := json.Unmarshal(w.Body.Bytes(), &x); e != nil {
			t.Fatal(e)
		}
		wire[method+" "+w.Result().Status[:3]] = w.Body.Bytes()
		return x.Data
	}
	call("", "", 401)
	call(other, "", 404)
	call(token, `{"reason":"a","reason":"b"}`, 400)
	call(token, `{"reason":null}`, 400)
	call(token, `{"reason":" "}`, 400)
	if v := call(token, "", 202); v.Status != "CLOSING" {
		t.Fatal(v)
	}
	call(token, `{"reason":"changed"}`, 409)
	requested := closeEvent(t, p, no, "OrderCloseRequested")
	mq, q := broker(t)
	mq.Timeout = 8 * time.Second
	if e = mq.DeclareSubscription(ctx, q, "#"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: p.db.DB, Timeout: 5 * time.Second}, Publisher: mq, Owner: "close", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 50, MaxAttempts: 10}
	receive := func(kind string) event.Envelope {
		t.Helper()
		if err := relay.Once(ctx); err != nil {
			t.Fatal(err)
		}
		var seen event.Envelope
		for i := 0; i < 25; i++ {
			ok, err := mq.ConsumeOne(ctx, q, func(c context.Context, v event.Envelope) error {
				if v.EventType == kind {
					seen = v
					if kind == "OrderCloseRequested" {
						return closer.Wake(c, v)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if seen.EventID != "" {
				return seen
			}
			if !ok {
				time.Sleep(50 * time.Millisecond)
			}
		}
		t.Fatal("missing " + kind)
		return seen
	}
	if v := receive("OrderCloseRequested"); v.EventID != requested.EventID {
		t.Fatal("unexpected event")
	}
	if e = closer.Wake(ctx, requested); e != nil {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "worker_tasks WHERE task_type='order.close'", 1)
	crashed := closer
	crashed.Inventory = lostRelease{o.Inventory}
	if e = crashed.Finish(ctx, no, "lost"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSING' AND release_phase='STARTED'", 1)
	if v, e := o.Inventory.GetReservation(ctx, inv.Normal, no); e != nil || v.Status != inv.Released {
		t.Fatal(v, e)
	}
	for _, e := range cartRace(5, func(i int) error { return closer.Registration().Handler(ctx, tasks.Task{BizKey: no, TraceID: "retry"}) }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	if v := call(token, "{}", 200); v.Closed == nil || v.Status != "CLOSED" {
		t.Fatal(v)
	}
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderClosed'", 1)
	invCount(t, p.riskFixture, "order_status_log WHERE to_status='CLOSED'", 1)
	if v, e := o.Inventory.GetStock(ctx, 1); e != nil || v.Available != 50 || v.Reserved != 0 || v.Sold != 0 {
		t.Fatal(v, e)
	}
	late := domain.Notice{Event: "late", Payment: m.No, Order: no, Trade: "T-late", Env: "test", Merchant: domain.Merchant, App: domain.App, Amount: m.Amount, Currency: "CNY", At: contract.Timestamp{Time: domain.Now()}, Status: "SUCCEEDED"}
	if e = s.Store.Callback(ctx, late); e != nil {
		t.Fatal(e)
	}
	consumer := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	ev := closeEvent(t, p, no, "PaymentSucceeded")
	for i := 0; i < 2; i++ {
		if e = consumer.Consume(ctx, ev); e != nil {
			t.Fatal(e)
		}
		if _, e = closer.Scan(ctx, 0); e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSED'", 1)
	invCount(t, p.riskFixture, "payment_refund WHERE refund_kind='SYSTEM' AND status='PENDING'", 1)
	call(operator, "admin", 403)
	call(root, "admin", 200)
	wire["OrderCloseRequested"] = mustJSON(t, requested)
	wire["OrderClosed"] = mustJSON(t, receive("OrderClosed"))
	if path := os.Getenv("ORDERSYS_CLOSE_FIXTURES"); path != "" {
		if e = os.WriteFile(path, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func TestCloseUnknown(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	no := payable(t, o, "unknown")
	v, _, e := s.Create(ctx, 1, no, "active")
	if e != nil {
		t.Fatal(e)
	}
	actor := mock.Actor{ID: 1, Request: "close"}
	if _, _, e = ch.Trigger(ctx, actor, v.No, "one", mock.Scenario{Kind: "UNKNOWN", Reason: "check"}); e != nil {
		t.Fatal(e)
	}
	if _, _, e = o.Cancel(ctx, 1, no, submitKey, "", "cancel"); e != nil {
		t.Fatal(e)
	}
	if e = closer.Finish(ctx, no, "unknown"); !errors.Is(e, od.ErrUncertain) {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSING' AND release_phase='NONE'", 1)
	if r, e := o.Inventory.GetReservation(ctx, inv.Normal, no); e != nil || r.Status != inv.Reserved {
		t.Fatal(r, e)
	}
	if _, _, e = ch.Trigger(ctx, actor, v.No, "two", mock.Scenario{Kind: "SUCCESS", Reason: "late"}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Verify(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	p.exec(t, "CREATE TRIGGER fail_refund BEFORE INSERT ON payment_refund FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fault'")
	if e = closer.Finish(ctx, no, "fail"); e == nil {
		t.Fatal("released without refund")
	}
	invCount(t, p.riskFixture, "order_main WHERE release_phase='NONE'", 1)
	p.exec(t, "DROP TRIGGER fail_refund")
	p.exec(t, "INSERT INTO order_payment_exception(order_no,payment_no,channel_trade_no,exception_type) SELECT order_no,payment_no,channel_trade_no,'SECOND_REASON' FROM order_payment_exception")
	another := payable(t, o, "another")
	if _, st, err := o.Cancel(ctx, 1, another, submitKey, "", "distinct"); err != nil || st != 202 {
		t.Fatal(st, err)
	}
	for _, e := range cartRace(3, func(i int) error { return closer.Finish(ctx, no, "recover") }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "order_payment_exception WHERE status='REFUND_CREATED'", 2)
	invCount(t, p.riskFixture, "payment_refund WHERE status='PENDING' AND refund_amount=(SELECT amount FROM payment_trade)", 1)
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSED'", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderPaid'", 0)
}
func TestCloseConcurrent(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	consumer := order.PaidConsumer{Store: o.Store, Trades: s.Store}
	success := func(key string) (string, event.Envelope) {
		no := payable(t, o, key)
		v, _, e := s.Create(ctx, 1, no, key)
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "test"}, v.No, key, mock.Scenario{Kind: "SUCCESS", Reason: "race"}); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Verify(ctx, v.No); e != nil {
			t.Fatal(e)
		}
		return no, closeEvent(t, p, no, "PaymentSucceeded")
	}
	no, ev := success("race")
	errs := cartRace(2, func(i int) error {
		if i == 0 {
			return consumer.Consume(ctx, ev)
		}
		_, _, e := o.Cancel(ctx, 1, no, submitKey, "", "race")
		return e
	})
	if errs[0] != nil || errs[1] != nil && errs[1].Error() != "ORDER_STATUS_CONFLICT" {
		t.Fatal(errs)
	}
	if e := closer.Finish(ctx, no, "race"); e != nil {
		t.Fatal(e)
	}
	var state string
	if e := p.db.Get(&state, "SELECT status FROM order_main WHERE order_no=?", no); e != nil {
		t.Fatal(e)
	}
	if errs[1] == nil {
		if state != "CLOSED" {
			t.Fatal(state)
		}
		invCount(t, p.riskFixture, "payment_refund", 1)
	} else {
		if state != "PAID" {
			t.Fatal(state)
		}
		invCount(t, p.riskFixture, "payment_refund", 0)
	}
	timely, paid := success("timely")
	unpaid := payable(t, o, "unpaid")
	boundary, bound := success("boundary")
	// Set the order deadline exactly to the verified paid_at for the equality case.
	var charge struct {
		At contract.Timestamp `json:"paid_at"`
	}
	if e := json.Unmarshal(bound.Payload, &charge); e != nil {
		t.Fatal(e)
	}
	if _, e := p.db.Exec("UPDATE order_main SET payment_deadline=? WHERE order_no=?", charge.At.Time, boundary); e != nil {
		t.Fatal(e)
	}
	if _, e := p.db.Exec("UPDATE order_main SET payment_deadline=UTC_TIMESTAMP(3) WHERE order_no IN (?,?)", timely, unpaid); e != nil {
		t.Fatal(e)
	}
	for _, e := range cartRace(4, func(i int) error { _, e := closer.Scan(ctx, 0); return e }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, e := range cartRace(4, func(i int) error {
		switch i {
		case 0:
			return consumer.Consume(ctx, paid)
		case 1:
			return consumer.Consume(ctx, bound)
		default:
			_, e := closer.Scan(ctx, 0)
			return e
		}
	}) {
		if e != nil {
			t.Fatal(e)
		}
	}
	invCount(t, p.riskFixture, "order_main WHERE order_no='"+timely+"' AND status='PAID' AND release_phase='NONE'", 1)
	invCount(t, p.riskFixture, "order_status_log WHERE to_status='CLOSING' AND operator_type='SYSTEM'", 3)
	invCount(t, p.riskFixture, "order_main WHERE status='CLOSED' AND close_reason='TIMEOUT' AND release_phase='DONE'", 2)
	invCount(t, p.riskFixture, "payment_refund WHERE order_no='"+boundary+"'", 1)
	invCount(t, p.riskFixture, "payment_refund WHERE order_no='"+timely+"'", 0)
	if r, e := o.Inventory.GetReservation(ctx, inv.Normal, timely); e != nil || r.Status != inv.Reserved {
		t.Fatal(r, e)
	}
	if _, _, e := s.Create(ctx, 1, unpaid, "after"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
}

func TestCloseStaleCreation(t *testing.T) {
	p, _, o, s, _, _ := paymentSetup(t)
	ctx := context.Background()
	closer := order.Closing{Recovery: o.Recovery, Payments: pay.Closer{Service: s}}
	r := od.Request{Address: 1, Items: []od.Buy{{SKU: 1, Quantity: 1}}}
	quote, e := o.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Quote = quote.ID
	r.Type = "NORMAL"
	o.Inventory = lostReserve{o.Inventory, true}
	m, st, e := o.Submit(ctx, risk.Input{IP: "192.0.2.20", UserID: 1, RequestID: "lost"}, "lost", r)
	if st != 202 || e != nil {
		t.Fatal(st, e)
	}
	p.exec(t, "UPDATE order_main SET updated_at=UTC_TIMESTAMP(3)-INTERVAL 1 HOUR")
	for _, err := range cartRace(3, func(i int) error { _, err := closer.Scan(ctx, 0); return err }) {
		if err != nil {
			t.Fatal(err)
		}
	}
	invCount(t, p.riskFixture, "order_main WHERE order_no='"+m.No+"' AND status='PENDING_PAYMENT'", 1)
	invCount(t, p.riskFixture, "inventory_reservation", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='OrderCreated'", 1)
}

// Exercise the upgrade with pre-existing TRD-005 review rows, independently
// of any migrations added after version 13.
func TestOrderCloseUpgrade(t *testing.T) {
	db, _ := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	files, e := filepath.Glob("../../migrations/*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for _, file := range files {
		name := filepath.Base(file)
		if name > "00013_order_close.sql" {
			continue
		}
		data, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	run := func(op string) {
		t.Helper()
		if err := migrate.Run(ctx, db.DB, dir, op, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	run("up")
	run("down")
	if _, e = db.ExecContext(ctx, "INSERT INTO order_payment_review(event_id,order_no,payment_no,channel_trade_no,reason) VALUES('E','O','P','T','NON_WINNER')"); e != nil {
		t.Fatal(e)
	}
	run("up")
	run("up")
	var n int
	if e = db.GetContext(ctx, &n, "SELECT COUNT(*) FROM order_payment_exception WHERE order_no='O' AND payment_no='P' AND channel_trade_no='T' AND exception_type='NON_WINNER' AND status='OPEN'"); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}
