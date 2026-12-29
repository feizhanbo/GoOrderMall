//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"ordersys/internal/modules/audit"
	order "ordersys/internal/modules/order/application"
	od "ordersys/internal/modules/order/domain"
	"ordersys/internal/modules/payment/api"
	pay "ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	httpay "ordersys/internal/modules/payment/transport/http"
	risk "ordersys/internal/modules/risk/api"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/outbox"
	"os"
	"strings"
	"testing"
	"time"
)

func payable(t *testing.T, s order.Service, key string) string {
	t.Helper()
	ctx := context.Background()
	r := od.Request{Address: 1, Items: []od.Buy{{SKU: 1, Quantity: 1}}}
	q, e := s.Preview(ctx, 1, r)
	if e != nil {
		t.Fatal(e)
	}
	r.Type = "NORMAL"
	r.Quote = q.ID
	m, st, e := s.Submit(ctx, risk.Input{IP: "192.0.2.65", UserID: 1, RequestID: "pay"}, key, r)
	if e != nil || st != 201 {
		t.Fatal(st, e)
	}
	return m.No
}
func paymentSetup(t *testing.T) (*catalog, *userFixture, order.Service, pay.Service, mock.Channel, string) {
	return paymentSetupWithAuthTimeout(t, 10*time.Second)
}
func paymentSetupWithAuthTimeout(t *testing.T, authTimeout time.Duration) (*catalog, *userFixture, order.Service, pay.Service, mock.Channel, string) {
	p, f, o, token := orderSetupWithAuthTimeout(t, authTimeout)
	store := db.Store{DB: p.db.DB, Timeout: 10 * time.Second, Env: "test"}
	if err := store.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	ch := mock.Channel{Store: store}
	return p, f, o, pay.Service{Store: store, Orders: o.Store, Channel: ch, Log: p.log}, ch, token
}

type lostPayment struct{ domain.Channel }

func (c lostPayment) Create(ctx context.Context, r domain.Record) (domain.Fact, error) {
	if _, e := c.Channel.Create(ctx, r); e != nil {
		return domain.Fact{}, e
	}
	return domain.Fact{}, context.DeadlineExceeded
}
func TestPaymentGate(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "one")
	nums := make([]string, 8)
	errs := cartRace(8, func(i int) error { v, _, e := s.Create(ctx, 1, no, fmt.Sprint(i%4)); nums[i] = v.No; return e })
	for i, e := range errs {
		if e != nil || nums[i] == "" || nums[i] != nums[0] {
			t.Fatal(e, nums)
		}
	}
	for _, table := range []string{"payment_order", "payment_attempt", "payment_mock_channel"} {
		invCount(t, p.riskFixture, table, 1)
	}
	invCount(t, p.riskFixture, "payment_key", 4)
	v, e := s.CloseAndQuery(ctx, no)
	if e != nil || v.Status != "CLOSED" || v.Payload != nil {
		t.Fatal(v, e)
	}
	if _, _, e = s.Create(ctx, 1, no, "new"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	if v, _, e = s.Create(ctx, 1, no, "0"); e != nil || v.Status != "CLOSED" {
		t.Fatal(v, e)
	}
	other := payable(t, o, "two")
	// One DB connection proves channel calls execute after the payment transaction.
	p.db.SetMaxOpenConns(1)
	lost := s
	lost.Channel = lostPayment{ch}
	m, st, e := lost.Create(ctx, 1, other, "0")
	if e != nil || st != 202 || m.Status != "UNKNOWN" || m.No == nums[0] || m.Payload != nil {
		t.Fatal(m, st, e)
	}
	if again, code, e := s.Create(ctx, 1, other, "new"); e != nil || again.No != m.No || code != 202 {
		t.Fatal(again, code, e)
	}
	invCount(t, p.riskFixture, "payment_mock_channel", 2)
	if v, e = s.Verify(ctx, m.No); e != nil || v.Status != "PROCESSING" || v.Payload == nil {
		t.Fatal(v, e)
	}
	expired := payable(t, o, "expired")
	p.exec(t, "UPDATE order_main SET payment_deadline=UTC_TIMESTAMP(3) WHERE order_no='"+expired+"'")
	if _, _, e = s.Create(ctx, 1, expired, "0"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	sealed := payable(t, o, "sealed")
	if v, e = s.CloseAndQuery(ctx, sealed); e != nil || v.Status != "CLOSED" {
		t.Fatal(v, e)
	}
	if _, _, e = s.Create(ctx, 1, sealed, "0"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	invCount(t, p.riskFixture, "payment_order", 2)
}
func TestPaymentHTTP(t *testing.T) {
	p, f, o, s, ch, user := paymentSetup(t)
	ctx := context.Background()
	other, _ := addressOwner(t, f, "buyer002")
	no := payable(t, o, "http")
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
	httpay.Register(userhttp.Authenticated(f.router, f.service), adminhttp.Authenticated(f.router, a), s, a, ch)
	wire := map[string]json.RawMessage{}
	call := func(auth, path, body, key string, status int) api.Payment {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d: %s", path, w.Code, status, w.Body.String())
		}
		wire[fmt.Sprintf("%s %s %d", method, path, status)] = w.Body.Bytes()
		var result struct{ Data api.Payment }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	list := "/api/v1/orders/" + no + "/payments"
	body := `{"channel":"MOCK","payment_method":"TEST"}`
	key := func(n int) string { return fmt.Sprintf("12345678-1234-4234-8234-%012d", n) }
	call("", list, body, key(1), 401)
	call("", list, "", "", 401)
	call(user, list, `{"channel":"MOCK","payment_method":"TEST","amount":1}`, key(1), 400)
	call(user, list, `{"channel":"MOCK","channel":"MOCK","payment_method":"TEST"}`, key(1), 400)
	call(user, list, `{"channel":"MOCK","payment_method":"TEST"}`, "bad", 400)
	call(other, list, body, key(1), 404)
	call(user, list, body, "", 400)
	call(user, list, strings.Replace(body, "{", `{"scenario":"SUCCESS",`, 1), key(1), 400)
	m := call(user, list, body, key(1), 201)
	if m.Payload == nil || m.Status != "PROCESSING" || m.Amount != 1 {
		t.Fatal(m)
	}
	if call(user, list, body, key(2), 200).No != m.No {
		t.Fatal("not reused")
	}
	detail := "/api/v1/payments/" + m.No
	trigger := "/admin/api/v1/mock/payments/" + m.No + "/trigger"
	call(other, detail, "", "", 404)
	call("", detail, "", "", 401)
	call(user, detail+"?unknown=1", "", "", 400)
	call(root, strings.Replace(trigger, m.No, "not-found", 1), `{"scenario":"SUCCESS","reason":"test"}`, key(1), 404)
	call(user, detail, "", "", 200)
	call(other, list, "", "", 404)
	call(user, list+"?page=0", "", "", 400)
	call(user, list, "", "", 200)
	scenario := func(kind string) string { return `{"scenario":"` + kind + `","reason":"test"}` }
	call("", trigger, scenario("SUCCESS"), key(1), 401)
	call(user, trigger, scenario("SUCCESS"), key(1), 401)
	call(operator, trigger, scenario("SUCCESS"), key(1), 403)
	call(root, trigger, scenario("DELAY"), key(1), 400)
	p.exec(t, "CREATE TRIGGER payment_fault BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fault'")
	call(root, trigger, scenario("SUCCESS"), key(1), 503)
	p.exec(t, "DROP TRIGGER payment_fault")
	invCount(t, p.riskFixture, "payment_mock_operation", 0)
	call(root, trigger, scenario("UNKNOWN"), key(1), 202)
	if v := call(user, list, body, key(3), 202); v.No != m.No || v.Payload != nil {
		t.Fatal(v)
	}
	call(root, trigger, scenario("UNKNOWN"), key(1), 200)
	call(root, trigger, scenario("FAILURE"), key(1), 409)
	call(root, trigger, scenario("FAILURE"), key(2), 202)
	// Exercise the independent query path before callback delivery.
	if _, err := s.Verify(ctx, m.No); err != nil {
		t.Fatal(err)
	}
	if v := call(user, list, body, key(2), 200); v.Status != "FAILED" || v.No != m.No {
		t.Fatal(v)
	}
	next := call(user, list, body, key(4), 201)
	if next.No == m.No {
		t.Fatal(next)
	}
	call(root, strings.Replace(trigger, m.No, next.No, 1), scenario("SUCCESS"), key(3), 202)
	// Exercise the independent query path before callback delivery.
	if _, err := s.Verify(ctx, next.No); err != nil {
		t.Fatal(err)
	}
	if v := call(user, list, body, key(4), 200); v.Status != "SUCCEEDED" || v.Payload != nil {
		t.Fatal(v)
	}
	call(user, list, body, key(5), 409)
	invCount(t, p.riskFixture, "order_main WHERE status='PENDING_PAYMENT'", 1)
	invCount(t, p.riskFixture, "payment_trade", 1)
	invCount(t, p.riskFixture, "outbox_events WHERE producer='payment' AND event_type='AdminOperationRecorded'", 3)
	for _, name := range []string{"AdminOperationRecorded", "PaymentSucceeded"} {
		var id string
		if e = p.db.Get(&id, "SELECT event_id FROM outbox_events WHERE producer='payment' AND event_type=? LIMIT 1", name); e != nil {
			t.Fatal(e)
		}
		rec, e := outbox.Read(ctx, p.db.DB, time.Second, id)
		if e != nil {
			t.Fatal(e)
		}
		if name == "AdminOperationRecorded" {
			consumer, err := audit.New(ctx, p.db.DB, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err = consumer.Consume(ctx, rec.Envelope); err != nil {
					t.Fatal(err)
				}
			}
			invCount(t, p.riskFixture, "audit_operation_log WHERE module='payment' AND action='payment.mock.trigger'", 1)
		}
		wire[name] = mustJSON(t, rec.Envelope)
	}
	if path := os.Getenv("ORDERSYS_PAYMENT_FIXTURES"); path != "" {
		if e = os.WriteFile(path, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}

type blockedChannel struct {
	domain.Channel
	entered, release chan struct{}
}

func (c blockedChannel) Create(ctx context.Context, r domain.Record) (domain.Fact, error) {
	close(c.entered)
	select {
	case <-c.release:
		return c.Channel.Create(ctx, r)
	case <-ctx.Done():
		return domain.Fact{}, ctx.Err()
	}
}
func TestPaymentRecovery(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	no := payable(t, o, "timeout")
	slow := s
	slow.Store.Timeout = 3 * time.Second
	slow.Channel = blockedChannel{ch, make(chan struct{}), make(chan struct{})}
	v, status, e := slow.Create(ctx, 1, no, "timeout")
	if e != nil || status != 202 || v.Status != "UNKNOWN" {
		t.Fatal(v, status, e)
	}
	if due, e := s.Store.Due(ctx); e != nil || due != v.No {
		t.Fatal(due, e)
	}
	// A fresh service instance resumes the same durable attempt after timeout.
	resumed := pay.Service{Store: s.Store, Orders: s.Orders, Channel: ch}
	wctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); resumed.Run(wctx) }()
	defer func() { stop(); <-done }()
	limit := time.Now().Add(8 * time.Second)
	for time.Now().Before(limit) {
		v, e = s.Get(ctx, 1, v.No)
		if e != nil {
			t.Fatal(e)
		}
		if v.Status == "PROCESSING" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if v.Status != "PROCESSING" {
		t.Fatal(v)
	}
	stop()
	<-done
	invCount(t, p.riskFixture, "payment_mock_channel", 1)
	actor := mock.Actor{ID: 1, Request: "test-control"}
	if _, _, e = ch.Trigger(ctx, actor, v.No, "one", mock.Scenario{Kind: "UNKNOWN", Reason: "check"}); e != nil {
		t.Fatal(e)
	}
	p.exec(t, "UPDATE payment_order SET unknown_since=UTC_TIMESTAMP(3)-INTERVAL 31 MINUTE")
	if v, e = s.Verify(ctx, v.No); e != nil || v.Status != "UNKNOWN" {
		t.Fatal(v, e)
	}
	invCount(t, p.riskFixture, "payment_order WHERE manual_at IS NOT NULL AND TIMESTAMPDIFF(SECOND,UTC_TIMESTAMP(3),next_check_at) BETWEEN 280 AND 300", 1)
	if v, e = s.CloseAndQuery(ctx, no); e != nil || v.Status != "UNKNOWN" {
		t.Fatal(v, e)
	}
	if _, _, e = s.Create(ctx, 1, no, "deny"); !errors.Is(e, domain.Conflict) {
		t.Fatal(e)
	}
	if _, _, e = ch.Trigger(ctx, actor, v.No, "two", mock.Scenario{Kind: "SUCCESS", Reason: "recover"}); e != nil {
		t.Fatal(e)
	}
	if v, e = s.CloseAndQuery(ctx, no); e != nil || v.Status != "SUCCEEDED" {
		t.Fatal(v, e)
	}
	invCount(t, p.riskFixture, "payment_order WHERE next_check_at IS NULL", 1)
	// The close tombstone must fence an INIT dispatched after close returns.
	n := payable(t, o, "race")
	b := blockedChannel{ch, make(chan struct{}), make(chan struct{})}
	racer := s
	racer.Channel = b
	result := make(chan error, 1)
	go func() { _, _, err := racer.Create(ctx, 1, n, "race"); result <- err }()
	select {
	case <-b.entered:
	case err := <-result:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("no dispatch")
	}
	closed, e := s.CloseAndQuery(ctx, n)
	close(b.release)
	if err := <-result; err != nil || e != nil || closed.Status != "CLOSED" {
		t.Fatal(closed, err, e)
	}
	invCount(t, p.riskFixture, "payment_mock_channel WHERE status='CLOSED'", 1)
}
func TestPaymentScenarios(t *testing.T) {
	p, _, o, s, ch, _ := paymentSetup(t)
	ctx := context.Background()
	for _, kind := range []string{"DELAY", "DROP", "DUPLICATE", "OUT_OF_ORDER", "DOUBLE_CHARGE"} {
		no := payable(t, o, kind)
		m, _, e := s.Create(ctx, 1, no, kind)
		if e != nil {
			t.Fatal(e)
		}
		sc := mock.Scenario{Kind: kind, Reason: "scenario"}
		if kind == "DELAY" {
			sc.Delay = 50
		}
		if _, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "scenarios"}, m.No, kind, sc); e != nil {
			t.Fatal(e)
		}
		if kind == "DELAY" {
			time.Sleep(60 * time.Millisecond)
		}
		if kind == "DOUBLE_CHARGE" {
			p.exec(t, "CREATE TRIGGER failed_event BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='failure'")
			if _, e = s.Verify(ctx, m.No); e == nil {
				t.Fatal("ignored failed event")
			}
			invCount(t, p.riskFixture, "payment_trade", 4)
			p.exec(t, "DROP TRIGGER failed_event")
			p.exec(t, "UPDATE payment_order SET check_until=UTC_TIMESTAMP(3) WHERE payment_no='"+m.No+"'")
		}
		v, e := s.Verify(ctx, m.No)
		if e != nil || v.Status != "SUCCEEDED" {
			t.Fatal(v, e)
		}
		events, e := ch.Notices(ctx, m.No)
		if e != nil {
			t.Fatal(e)
		}
		switch kind {
		case "DROP":
			if len(events) != 0 {
				t.Fatal(events)
			}
		case "DUPLICATE":
			if len(events) != 2 || events[0] != events[1] {
				t.Fatal(events)
			}
		case "OUT_OF_ORDER":
			if len(events) != 2 || events[1].Status != "PROCESSING" {
				t.Fatal(events)
			}
		case "DOUBLE_CHARGE":
			if len(events) != 2 || events[0].Trade == events[1].Trade {
				t.Fatal(events)
			}
		default:
			if len(events) != 1 {
				t.Fatal(events)
			}
		}
	}
	invCount(t, p.riskFixture, "payment_trade", 6)
	invCount(t, p.riskFixture, "payment_gate WHERE winner_trade_id IS NOT NULL", 5)
	invCount(t, p.riskFixture, "outbox_events WHERE event_type='PaymentSucceeded'", 6)
}
