//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"ordersys/internal/modules/admin"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	audit "ordersys/internal/modules/audit/api"
	inv "ordersys/internal/modules/inventory/api"
	sk "ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	db "ordersys/internal/modules/seckill/infrastructure"
	sechttp "ordersys/internal/modules/seckill/transport/http"
	"ordersys/internal/modules/user"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
)

type pausedInventory struct {
	inv.QuotaService
	reached, resume chan struct{}
}

func (i *pausedInventory) QueryQuota(ctx context.Context, k inv.QuotaKey) (inv.Quota, error) {
	q, err := i.QuotaService.QueryQuota(ctx, k)
	if err == nil && i.reached != nil {
		close(i.reached)
		i.reached = nil
		select {
		case <-i.resume:
		case <-ctx.Done():
			return q, ctx.Err()
		}
	}
	return q, err
}

func TestActivity(t *testing.T) { runActivity(t, false) }
func runActivity(t *testing.T, admission bool) {
	// Allow for instrumented password hashing during fixture setup under -race.
	p := catalogTestWithAuthTimeout(t, 45*time.Second)
	p.seed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	auth, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 30*time.Second)
	must(e)
	users, e := user.New(ctx, p.db.DB, []byte(strings.Repeat("u", 32)), p.svc, 30*time.Second)
	must(e)
	f := &userFixture{riskFixture: p.riskFixture, service: users}
	f.register(t, "seckill_user")
	token := f.login(t, "seckill_user").AccessToken
	stock := invService(t, p.riskFixture)
	_, e = adjust(stock, "start", change(1, 7))
	must(e)
	svc := app.Campaigns{Store: db.Store{DB: p.db.DB}, Products: p.service, Inventory: stock, Cache: db.Cache{Client: p.r, Prefix: p.prefix + "seckill:"}, Timeout: 10 * time.Second}
	sechttp.Register(userhttp.Authenticated(p.http, users), adminhttp.Authenticated(p.http, auth), svc, auth)
	wire := map[string]json.RawMessage{}
	call := func(who, method, path, body string, key int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		if who != "" {
			r.Header.Set("Authorization", "Bearer "+who)
		}
		r.Header.Set("Content-Type", "application/json")
		if key > 0 {
			r.Header.Set("Idempotency-Key", fmt.Sprintf("12345678-1234-4234-8234-%012d", key))
		}
		w := httptest.NewRecorder()
		p.http.ServeHTTP(w, r)
		return w
	}
	check := func(who, method, path, body string, key, status int, label string) string {
		t.Helper()
		w := call(who, method, path, body, key)
		if w.Code != status {
			t.Fatalf("%s %s wanted %d got %d %s", method, path, status, w.Code, w.Body.String())
		}
		if label != "" {
			wire[fmt.Sprintf("%s:%d", label, status)] = w.Body.Bytes()
		}
		return w.Body.String()
	}
	const acts = "/admin/api/v1/seckill/activities"
	const sessions = "/admin/api/v1/seckill/sessions"
	const pub = "/api/v1/seckill/activities"
	const path = "/api/v1/seckill/sessions/1"
	write := func(route, body string, key, status int, label string) string {
		t.Helper()
		return check(p.root, "POST", route, body, key, status, label)
	}
	read := func(path string, status int, label string) string {
		t.Helper()
		return check(token, "GET", path, "", 0, status, label)
	}
	now := time.Now().UTC()
	ts := func(n int) string { return now.Add(time.Duration(n) * time.Hour).Format("2006-01-02T15:04:05.000Z") }
	window := fmt.Sprintf(`"start_at":"%s","end_at":"%s","reason":"launch"`, ts(-1), ts(2))
	create := `{"activity_no":"ACT","name":"test",` + window + "}"
	edit := `{"name":"updated","version":"1",` + window + "}"
	session := `{"activity_id":"1","version":"2","session_no":"S1","items":[{"sku_id":"1","seckill_price":999,"planned_quota":4,"per_user_limit":2}],` + window + "}"
	action := func(n int) string { return fmt.Sprintf(`{"version":"%d","reason":"launch"}`, n) }
	check("", "GET", pub, "", 0, 401, "")
	check("", "POST", acts, create, 1, 401, "")
	check(p.operator, "GET", sessions+"/1/metrics", "", 0, 403, "")
	check(p.auditor, "GET", "/admin/api/v1/seckill/requests", "", 0, 403, "")
	check(p.operator, "POST", acts, create, 1, 403, "createSeckillActivity")
	check(p.auditor, "POST", acts, create, 1, 403, "")
	write(acts, create, 0, 400, "")
	write(acts, strings.Replace(create, ts(2), ts(-1), 1), 1, 400, "")
	write(acts, create, 1, 201, "createSeckillActivity")
	write(acts, create, 1, 200, "createSeckillActivity")
	write(acts, strings.Replace(create, "test", "other", 1), 1, 409, "")
	write(acts+"/1/publish", action(1), 2, 409, "")
	check(p.root, "PATCH", acts+"/1", edit, 3, 200, "editSeckillActivity")
	check(p.root, "PATCH", acts+"/1", edit, 4, 409, "")
	write(sessions, strings.Replace(session, "999", "0", 1), 5, 400, "")
	write(sessions, strings.Replace(session, "999", "18446744073709551615", 1), 5, 422, "")
	write(sessions, strings.Replace(session, "quota\":4", "quota\":0", 1), 5, 400, "")
	write(sessions, strings.Replace(session, ts(2), ts(3), 1), 5, 400, "")
	write(sessions, session, 5, 201, "createSeckillSession")
	read(path, 404, "")
	p.exec(t, "CREATE TRIGGER no_publish BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	write(acts+"/1/publish", action(3), 6, 503, "")
	requireCount(t, p.db, "worker_tasks WHERE task_type='seckill.warm.v1'", 0)
	p.exec(t, "DROP TRIGGER no_publish")
	write(acts+"/1/publish", action(3), 6, 202, "publishSeckillActivity")
	write(acts+"/1/publish", action(3), 6, 200, "publishSeckillActivity")
	write(acts+"/1/publish", action(4), 7, 409, "")
	read(pub+"/1", 404, "getSeckillActivity")
	store := tasks.Store{DB: p.db.DB, Timeout: 5 * time.Second}
	job := func(id int, kind string) tasks.Task {
		t.Helper()
		var no string
		must(p.db.GetContext(ctx, &no, "SELECT task_no FROM worker_tasks WHERE task_type=? AND biz_key=?", kind, fmt.Sprint(id)))
		job, e := store.ReadByNo(ctx, no)
		must(e)
		return job
	}
	warm, cleanup := svc.Registrations()[0].Handler, svc.Registrations()[1].Handler
	j := job(1, app.WarmTask)
	wire["job:0"] = j.Payload
	stale := j
	stale.Payload = []byte(`{"activity_id":"1","version":"3"}`)
	if warm(ctx, stale) == nil {
		t.Fatal("stale task")
	}
	cacheKey := svc.Cache.Key(sk.Session{ID: 1, Epoch: 1})
	must(p.r.HSet(ctx, cacheKey, "version", "7").Err())
	if warm(ctx, j) == nil {
		t.Fatal("mismatched cache published")
	}
	read(path, 404, "")
	requireCount(t, p.db, "inventory_seckill_ledger", 1)
	must(p.r.Del(ctx, cacheKey).Err())
	p.exec(t, "CREATE TRIGGER interrupt_warm BEFORE UPDATE ON seckill_session FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='interrupt'")
	if warm(ctx, j) == nil {
		t.Fatal("publish transaction should fail")
	}
	read(path, 404, "")
	if state, e := p.r.HGet(ctx, cacheKey, "state").Result(); e != nil || state != "READY" {
		t.Fatal(state, e)
	}
	p.exec(t, "DROP TRIGGER interrupt_warm")

	must(warm(ctx, j))
	must(warm(ctx, j))
	requireCount(t, p.db, "inventory_seckill_ledger", 1)
	fields, e := p.r.HGetAll(ctx, cacheKey).Result()
	must(e)
	if fields["1:available"] != "4" || fields["1:price"] != "999" || fields["version"] != "1" || fields["activity_version"] != "4" {
		t.Fatal(fields)
	}
	read(pub, 200, "listSeckillActivities")
	read(pub+"/1", 200, "getSeckillActivity")
	if !strings.Contains(read(path, 200, "getSeckillSession"), "OPEN") {
		t.Fatal("wrong effective status")
	}
	if admission {
		exerciseAdmission(t, ctx, p, f, svc, token, cacheKey, call)
		// Disable after XADD but before acceptance can commit.
		write(acts, strings.Replace(create, "ACT", "STOP", 1), 21, 201, "")
		second := strings.NewReplacer(`"activity_id":"1"`, `"activity_id":"2"`, `"version":"2"`, `"version":"1"`, "S1", "STOP2", `"planned_quota":4`, `"planned_quota":2`).Replace(session)
		write(sessions, second, 22, 201, "")
		write(acts+"/2/publish", action(2), 23, 202, "")
		must(warm(ctx, job(2, app.WarmTask)))
		p.exec(t, "CREATE TRIGGER interrupt_accept BEFORE UPDATE ON seckill_request FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='abort'")
		const stopBody = `{"sku_id":"1","quantity":1,"address_id":"1","session_version":"1"}`
		const route = "/api/v1/seckill/sessions/2/requests"
		check(token, "POST", route, stopBody, 5, 503, "")
		p.exec(t, "DROP TRIGGER interrupt_accept")
		k := svc.Cache.Key(sk.Session{ID: 2, Epoch: 1})
		if p.r.HGet(ctx, k, "1:available").Val() != "1" {
			t.Fatal("missing provisional hold")
		}
		write(acts+"/2/disable", action(3), 24, 200, "")
		var request string
		must(p.db.GetContext(ctx, &request, "SELECT request_no FROM seckill_request WHERE session_id=2 AND status='PREPARED'"))
		var taskNo string
		must(p.db.GetContext(ctx, &taskNo, "SELECT task_no FROM worker_tasks WHERE task_type=? AND biz_key=?", app.VerifyTask, request))
		verifyTask, err := store.ReadByNo(ctx, taskNo)
		must(err)
		handler := app.Admission{Campaigns: svc}.Registration().Handler
		must(handler(ctx, verifyTask))
		must(handler(ctx, verifyTask))
		requireCount(t, p.db, "seckill_request WHERE session_id=2 AND status='REJECTED' AND failure_code='SECKILL_ENDED'", 1)
		requireCount(t, p.db, "seckill_limit_operation WHERE session_id=2", 0)
		if p.r.HGet(ctx, k, "1:available").Val() != "2" || p.r.HGet(ctx, k, "1:user:1").Val() != "0" {
			t.Fatal("stopped session leaked quota")
		}
		check(token, "POST", route, stopBody, 5, 422, "")
		return
	}
	write(acts+"/1/disable", action(4), 8, 200, "disableSeckillActivity")
	must(warm(ctx, j))
	read(path, 404, "")
	requireCount(t, p.db, "seckill_session WHERE admission_enabled=1", 0)
	requireCount(t, p.db, "worker_tasks WHERE task_type='seckill.cancel.v1'", 0)
	// Session 2 allocates, session 3 cannot. Only unpublished allocations are drained.
	write(acts, strings.Replace(create, "ACT", "B", 1), 9, 201, "")
	b := strings.Replace(strings.Replace(strings.Replace(session, "activity_id\":\"1", "activity_id\":\"2", 1), "version\":\"2", "version\":\"1", 1), "S1", "S2", 1)
	b = strings.Replace(b, "quota\":4", "quota\":2", 1)
	write(sessions, b, 10, 201, "")
	b = strings.Replace(strings.Replace(strings.Replace(b, "S2", "S3", 1), ts(-1), ts(0), 1), "version\":\"1", "version\":\"2", 1)
	write(sessions, b, 11, 201, "")
	write(acts+"/2/publish", action(3), 12, 202, "")
	partial := job(2, app.WarmTask)
	if e = warm(ctx, partial); !errors.Is(e, inv.ErrInsufficient) {
		t.Fatal(e)
	}
	read(pub+"/2", 404, "")
	requireCount(t, p.db, "inventory_stock WHERE available_stock=1 AND seckill_locked_stock=6", 1)
	write(acts+"/2/disable", action(4), 13, 200, "")
	cancelJob := job(2, app.CancelTask)
	wire["job:1"] = cancelJob.Payload
	must(cleanup(ctx, cancelJob))
	must(cleanup(ctx, cancelJob))
	must(warm(ctx, partial))
	requireCount(t, p.db, "inventory_stock WHERE available_stock=3 AND seckill_locked_stock=4", 1)
	_, e = stock.AllocateQuota(ctx, inv.QuotaKey{SessionID: 3, SKU: 1, Warehouse: "DEFAULT"}, 2)
	if !errors.Is(e, inv.ErrTerminal) {
		t.Fatal("late allocation", e)
	}
	// Stop after real allocation while publication is still in flight.
	write(acts, strings.Replace(create, "ACT", "C", 1), 14, 201, "")
	c := strings.NewReplacer(`"activity_id":"2"`, `"activity_id":"3"`, `"version":"2"`, `"version":"1"`, "S3", "S4").Replace(b)
	write(sessions, c, 15, 201, "")
	write(acts+"/3/publish", action(2), 16, 202, "")
	racing := job(3, app.WarmTask)
	reached, resume := make(chan struct{}), make(chan struct{})
	concurrent := svc
	concurrent.Inventory = &pausedInventory{stock, reached, resume}
	done := make(chan error, 1)
	go func() { done <- concurrent.Registrations()[0].Handler(ctx, racing) }()
	select {
	case <-reached:
	case err := <-done:
		t.Fatal("unexpected warm result", err)
	case <-time.After(15 * time.Second):
		t.Fatal("allocation stalled")
	}
	write(acts+"/3/disable", action(3), 17, 200, "")
	close(resume)
	must(<-done)
	read(pub+"/3", 404, "")
	must(cleanup(ctx, job(3, app.CancelTask)))
	requireCount(t, p.db, "inventory_stock WHERE available_stock=3 AND seckill_locked_stock=4", 1)
	requireCount(t, p.db, "seckill_session WHERE admission_enabled=1", 0)
	var ids []string
	must(p.db.SelectContext(ctx, &ids, "SELECT event_id FROM outbox_events WHERE aggregate_type IN ('SeckillActivity','SeckillSession') ORDER BY id"))
	if len(ids) != 14 {
		t.Fatal("audit count", len(ids))
	}
	for i, id := range ids {
		record, e := outbox.Read(ctx, p.db.DB, time.Second, id)
		must(e)
		_, e = audit.Decode(record.Envelope)
		must(e)
		wire[fmt.Sprintf("event:%d", i)], e = json.Marshal(record.Envelope)
		must(e)
	}
	if file := os.Getenv("ORDERSYS_ACTIVITY_FIXTURES"); file != "" {
		raw, e := json.Marshal(wire)
		must(e)
		must(os.WriteFile(file, raw, 0600))
	}
}
