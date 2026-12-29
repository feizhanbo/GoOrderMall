//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"ordersys/internal/shared/event"

	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"net/http/httptest"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	ah "ordersys/internal/modules/admin/transport/http"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/level"
	"ordersys/internal/modules/level/api"
	lh "ordersys/internal/modules/level/transport/http"
	order "ordersys/internal/modules/order/api"
	odb "ordersys/internal/modules/order/infrastructure"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/outbox"
	"strings"
	"testing"
	"time"
)

type delivery struct{ f order.Contribution }

func (d delivery) ClaimContribution(context.Context) (order.Contribution, bool, error) {
	return d.f, true, nil
}
func (d delivery) AckContribution(context.Context, uint64) error { return nil }

func TestLevelLedger(t *testing.T) {
	ctx, x := pointSetup(t)
	s := level.Service{DB: x.Store.DB, Timeout: 15 * time.Second}
	post := func(kind, no, original string, n uint64) error {
		_, e := s.Deliver(ctx, delivery{order.Contribution{Kind: kind, Source: no, Order: original, User: 7, Amount: n}})
		return e
	}
	check := func(cents uint64, code string) {
		t.Helper()
		v, e := s.Current(ctx, 7)
		if e != nil || v.Amount != cents || v.Points != cents/100 || v.Code != code {
			t.Fatal(v, e)
		}
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(0, "BASIC")
	if e := post("REFUND", "r", "a", 60); e != api.Waiting {
		t.Fatal(e)
	}
	must(post("PAID", "a", "a", 100000))
	check(100000, "SILVER")
	must(post("REFUND", "r", "a", 60))
	must(post("REFUND", "r", "a", 60))
	check(99940, "BASIC")
	must(post("PAID", "b", "b", 60))
	check(100000, "SILVER")
	must(post("REFUND", "r2", "a", 99940))
	check(60, "BASIC")
	must(post("PAID", "c", "c", 50))
	check(110, "BASIC")
	if e := post("LOTTERY_REWARD", "foo", "foo", 100000); e != api.Invalid {
		t.Fatal(e)
	}
	if e := post("PAID", "a", "a", 1); e != api.Conflict {
		t.Fatal(e)
	}
	v, e := s.LevelPage(ctx, 0, 10)
	if e != nil || len(v) != 1 || !v[0].Valid {
		t.Fatal(v, e)
	}
	_, e = x.Store.DB.ExecContext(ctx, "UPDATE level_user SET contribution_amount=0 WHERE user_id=7")
	must(e)
	v, e = s.LevelPage(ctx, 0, 10)
	if e != nil || v[0].Valid {
		t.Fatal(v, e)
	}
}

func TestLevelPublish(t *testing.T) {
	p, _, o, pay, ch, _ := paymentSetupWithAuthTimeout(t, 45*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	p.exec(t, "UPDATE product_sku SET sale_price=40000 WHERE id=1")
	no, _ := refundPaid(t, p, o, pay, ch)
	s := level.Service{DB: p.db.DB, Timeout: 20 * time.Second}
	src := odb.Store{DB: p.db.DB, Timeout: s.Timeout}
	for _, cmd := range []string{"down", "up", "up"} {
		must(migrate.Run(ctx, p.db.DB, "../../migrations", cmd, io.Discard))
	}
	ok, e := s.Deliver(ctx, src)
	must(e)
	if !ok {
		t.Fatal("missing backfill")
	}
	old, e := s.Current(ctx, 1)
	must(e)
	if old.Amount != 120000 || old.Code != "SILVER" {
		t.Fatal(old)
	}
	auth, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 45*time.Second)
	must(e)
	var tokens [2]string
	for i, name := range []string{"root_admin", "audit_admin"} {
		cr := ad.Credentials{Account: name, Password: "strong-password-123"}
		change := ad.Change{Operation: "bootstrap", Credentials: cr}
		if i == 1 {
			change.Operation = "create"
			change.Roles = []string{"AUDITOR"}
		}
		_, e = auth.Manage(ctx, tokens[0], change)
		must(e)
		v, e := auth.Login(ctx, cr, ad.Meta{RequestID: "level", IP: "192.0.2.9"})
		must(e)
		tokens[i] = v.AccessToken
	}
	g := gin.New()
	g.Use(func(c *gin.Context) { c.Set("request_id", "level-test"); c.Next() })
	lh.RegisterAdmin(ah.Authenticated(g, auth), s, auth)
	lh.Register(g.Group("/api/v1", func(c *gin.Context) { c.Set("user_identity", user.Identity{UserID: 1}) }), s)
	rules, e := s.Rules(ctx)
	must(e)
	rules.Rules[1].Minimum = 1500
	data, e := json.Marshal(api.Publish{Expected: rules.Version, Reason: "test", Rules: rules.Rules})
	must(e)
	call := func(token, key string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/admin/api/v1/levels/rules/publish", strings.NewReader(string(data)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Idempotency-Key", key)
		g.ServeHTTP(w, r)
		return w.Code
	}
	if code := call(tokens[1], "00000000-0000-4000-8000-000000000003"); code != 403 {
		t.Fatal(code)
	}
	if code := call("", "missing"); code != 401 {
		t.Fatal(code)
	}
	type response struct {
		k    string
		code int
	}
	out := make(chan response, 2)
	for i := 0; i < 2; i++ {
		go func(k string) { out <- response{k, call(tokens[0], k)} }(fmt.Sprintf("00000000-0000-4000-8000-00000000000%d", i))
	}
	first, second := <-out, <-out
	if first.code != 200 {
		first, second = second, first
	}
	if first.code != 200 || second.code != 409 || call(tokens[0], first.k) != 200 {
		t.Fatal(first, second)
	}
	_, e = s.Deliver(ctx, delivery{order.Contribution{User: 1, Kind: "PAID", Order: no, Source: no, Amount: 120000}})
	must(e)
	v, e := s.Current(ctx, 1)
	must(e)
	if v.Version != "2" || v.Code != "BASIC" || v.Amount != 120000 || old.Version != "1" {
		t.Fatal(v)
	}
	for _, path := range []string{"me", "rules"} {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/levels/"+path, nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	var eventID string
	must(p.db.GetContext(ctx, &eventID, "SELECT event_id FROM outbox_events WHERE producer='level' AND event_type='AdminOperationRecorded'"))
	rec, e := outbox.Read(ctx, p.db.DB, s.Timeout, eventID)
	must(e)
	mq, queue := broker(t)
	for _, kind := range []string{"LevelChanged", "AdminOperationRecorded"} {
		var eid string
		must(p.db.GetContext(ctx, &eid, "SELECT event_id FROM outbox_events WHERE producer='level' AND event_type=? LIMIT 1", kind))
		msg, err := outbox.Read(ctx, p.db.DB, s.Timeout, eid)
		must(err)
		must(mq.DeclareSubscription(ctx, queue, msg.RoutingKey))
		must(mq.Publish(ctx, msg.RoutingKey, msg.Envelope))
		ok, err := mq.ConsumeOne(ctx, queue, func(ctx context.Context, v event.Envelope) error {
			if v.EventID != eid {
				return api.Conflict
			}
			return nil
		})
		must(err)
		if !ok {
			t.Fatal("missing event", kind)
		}
	}
	_, e = audit.Decode(rec.Envelope)
	must(e)
	invCount(t, p.riskFixture, "level_contribution_ledger", 1)
	invCount(t, p.riskFixture, "level_rule_version WHERE status='ACTIVE'", 1)
	invCount(t, p.riskFixture, "level_change_log", 2)
}
