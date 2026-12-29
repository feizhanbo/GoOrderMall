//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	risk "ordersys/internal/modules/risk/api"
	sk "ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	sechttp "ordersys/internal/modules/seckill/transport/http"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/platform/tasks"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAdmission(t *testing.T) { runActivity(t, true) }

func exerciseAdmission(t *testing.T, ctx context.Context, p *catalog, f *userFixture, svc app.Campaigns, token, hash string, call func(string, string, string, string, int) *httptest.ResponseRecorder) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	resolver, e := clientip.New(nil)
	must(e)
	a := app.Admission{Campaigns: svc, Users: f.service, Risks: p.svc}
	userhttp.Register(p.http, f.service, resolver)
	sechttp.RegisterAdmission(userhttp.Authenticated(p.http, f.service), a, resolver)
	other, _ := addressOwner(t, f, "seckill_other")
	wire := map[string]json.RawMessage{}
	check := func(who, method, path, body string, key, status int, label string) *httptest.ResponseRecorder {
		t.Helper()
		w := call(who, method, path, body, key)
		if w.Code != status {
			t.Fatalf("%s %d want %d got %d %s", path, key, status, w.Code, w.Body.String())
		}
		if label != "" {
			wire[fmt.Sprintf("%s:%d", label, status)] = w.Body.Bytes()
		}
		return w
	}
	check(token, "POST", addresses, addressBody, 0, 201, "")
	check(other, "POST", addresses, addressBody, 0, 201, "")
	const path = "/api/v1/seckill/sessions/1/requests"
	const query = "/api/v1/seckill/requests/"
	const body = `{"sku_id":"1","quantity":1,"address_id":"1","session_version":"1"}`
	second := strings.Replace(body, `"address_id":"1"`, `"address_id":"2"`, 1)
	submit := func(who, b string, k, status int) *httptest.ResponseRecorder {
		t.Helper()
		return check(who, "POST", path, b, k, status, "submitSeckill")
	}
	clearRisk := func() {
		keys, e := p.r.Keys(ctx, p.prefix+"seckill:{1}:user:*").Result()
		must(e)
		if len(keys) > 0 {
			must(p.r.Del(ctx, keys...).Err())
		}
	}
	submit("", body, 1, 401)
	check("", "GET", query+"unknown", "", 0, 401, "getSeckillResult")
	submit(token, body, 0, 400)
	submit(token, body+"{}", 1, 400)
	submit(token, second, 1, 404)
	submit(token, strings.Replace(body, `"session_version":"1"`, `"session_version":"2"`, 1), 2, 409)
	p.exec(t, "INSERT INTO risk_blacklist(subject_type,subject_value,starts_at) VALUES('USER','1',UTC_TIMESTAMP(3))")
	submit(token, body, 3, 403)
	p.exec(t, "DELETE FROM risk_blacklist WHERE subject_type='USER' AND subject_value='1'")
	clearRisk()
	stream := hash + ":requests"
	must(p.r.Set(ctx, stream, "wrong-type", 0).Err())
	submit(token, body, 4, 503)
	if p.r.HGet(ctx, hash, "1:available").Val() != "4" {
		t.Fatal("queue failure leaked stock")
	}
	must(p.r.Del(ctx, stream).Err())
	verify := func() {
		var list []string
		must(p.db.SelectContext(ctx, &list, "SELECT task_no FROM worker_tasks WHERE task_type='seckill.verify.v1'"))
		if len(list) == 0 {
			t.Fatal("missing recovery")
		}
		store := tasks.Store{DB: p.db.DB, Timeout: 5 * time.Second}
		for _, no := range list {
			job, e := store.ReadByNo(ctx, no)
			must(e)
			must(a.Registration().Handler(ctx, job))
		}
	}
	verify()
	requireCount(t, p.db, "seckill_request WHERE status='REJECTED'", 1)
	submit(token, body, 4, 409)
	clearRisk()
	results := make(chan *httptest.ResponseRecorder, 6)
	for i := 0; i < 6; i++ {
		go func() { results <- call(token, "POST", path, body, 5) }()
	}
	var accepted sk.Accepted
	count := 0
	for i := 0; i < 6; i++ {
		w := <-results
		switch w.Code {
		case 202:
			count++
			data(t, w, &accepted)
			wire["submitSeckill:202"] = w.Body.Bytes()
		case 200, 503:
		default:
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if count != 1 || accepted.Status != "ACCEPTED" || accepted.No == "" {
		t.Fatal(count, accepted)
	}
	submit(token, body, 5, 200)
	submit(token, second, 5, 409)
	check(other, "GET", query+accepted.No, "", 0, 404, "getSeckillResult")
	check(token, "GET", query+accepted.No, "", 0, 200, "getSeckillResult")
	requireCount(t, p.db, "seckill_request WHERE status='ACCEPTED' AND unit_price=999 AND order_no IS NULL AND JSON_UNQUOTE(JSON_EXTRACT(address_snapshot,'$.address_id'))='1' AND JSON_UNQUOTE(JSON_EXTRACT(sku_snapshot,'$.sku_name'))='small'", 1)
	for i := 6; i < 10; i++ {
		go func(k int) { results <- call(token, "POST", path, body, k) }(i)
	}
	wins := 0
	for i := 0; i < 4; i++ {
		w := <-results
		if w.Code == 202 {
			wins++
		} else if w.Code != 409 || !strings.Contains(w.Body.String(), "SECKILL_LIMIT_EXCEEDED") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if wins != 1 {
		t.Fatal("limit race", wins)
	}
	submit(token, body, 10, 429)
	submit(token, body, 5, 200)
	requireCount(t, p.db, "seckill_user_quota WHERE user_id=1 AND reserved_qty=2", 1)
	// Interrupted after XADD: no 202, no partial SQL hold. Probe the original event.
	p.exec(t, "CREATE TRIGGER stop_accept BEFORE UPDATE ON seckill_request FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='abort'")
	submit(other, second, 5, 503)
	requireCount(t, p.db, "seckill_limit_operation WHERE user_id=2", 0)
	p.exec(t, "DROP TRIGGER stop_accept")
	verify()
	verify()
	submit(other, second, 5, 200)
	submit(other, second, 11, 202)
	requireCount(t, p.db, "seckill_request WHERE status='ACCEPTED'", 4)
	requireCount(t, p.db, "seckill_limit_operation WHERE status='HELD'", 4)
	rows, e := p.r.XRange(ctx, stream, "-", "+").Result()
	must(e)
	if len(rows) != 4 || p.r.HGet(ctx, hash, "1:available").Val() != "0" {
		t.Fatal("incorrect queue or inventory", len(rows))
	}
	for i, row := range rows {
		raw := row.Values["event"].(string)
		if strings.Contains(raw, "张三") || strings.Contains(raw, "000123") {
			t.Fatal("PII")
		}
		wire[fmt.Sprintf("queue:%d", i)] = json.RawMessage(raw)
	}
	// A different owner has no holds but the shared quota is exhausted.
	third, _ := addressOwner(t, f, "seckill_third")
	check(third, "POST", addresses, addressBody, 0, 201, "")
	thirdBody := strings.Replace(body, `"address_id":"1"`, `"address_id":"3"`, 1)
	if !strings.Contains(submit(third, thirdBody, 5, 409).Body.String(), "SECKILL_SOLD_OUT") {
		t.Fatal("not sold out")
	}
	// Exercise the real Lua numeric path in a private epoch, never modify the published counter.
	copyKey := svc.Cache.Key(sk.Session{ID: 1, Epoch: 99})
	fields, e := p.r.HGetAll(ctx, hash).Result()
	must(e)
	values := map[string]any{}
	for k, v := range fields {
		if !strings.HasPrefix(k, "request:") && !strings.Contains(k, ":user:") && k != "last_stream_id" {
			values[k] = v
		}
	}
	values["epoch"] = "99"
	values["1:available"] = "18446744073709551615"
	must(p.r.HSet(ctx, copyKey, values).Err())
	r := sk.Request{No: "SKR-private", Session: 1, User: 3, Epoch: 99, Submit: sk.Submit{SKU: 1, Quantity: 2, Version: 1}, Price: 999, Created: time.Now().UTC().Truncate(time.Millisecond), Event: "12345678-1234-4234-8234-000000000001", Trace: "private", Snapshot: make([]byte, 32)}
	run := func(mode string) {
		t.Helper()
		reason, e := svc.Cache.Queue(ctx, r, sk.Activity{ID: 1, Version: 4}, sk.Item{Limit: 2}, mode)
		must(e)
		if reason != "" {
			t.Fatal(reason)
		}
	}
	run("admit")
	run("admit")
	if p.r.HGet(ctx, copyKey, "1:available").Val() != "18446744073709551613" || p.r.XLen(ctx, copyKey+":requests").Val() != 1 {
		t.Fatal("inexact debit or duplicate XADD")
	}
	run("undo")
	run("undo")
	if p.r.HGet(ctx, copyKey, "1:available").Val() != "18446744073709551615" || p.r.HGet(ctx, copyKey, "1:user:3").Val() != "0" {
		t.Fatal("incorrect reversal")
	}
	// Per-IP window is independent of user limits and of other sessions.
	in := risk.Input{Scene: "SECKILL", Realm: "USER", SessionID: 100, IP: "192.0.2.17", RequestID: "admission", RequestKey: "12345678-1234-4234-8234-000000000001"}
	for i := 1; i <= 101; i++ {
		in.UserID = uint64(i)
		d, e := p.svc.Check(ctx, in)
		must(e)
		if d.Allowed() != (i <= 100) {
			t.Fatal("IP rate", i, d)
		}
	}
	in.SessionID++
	d, e := p.svc.Check(ctx, in)
	must(e)
	if !d.Allowed() {
		t.Fatal("session scope")
	}
	must(p.r.Del(ctx, hash, stream).Err())
	check(token, "GET", query+accepted.No, "", 0, 200, "getSeckillResult")
	submit(token, body, 5, 200)
	clearRisk()
	submit(token, body, 20, 503)
	requireCount(t, p.db, "seckill_request WHERE status='PREPARED'", 0)
	if file := os.Getenv("ORDERSYS_ADMISSION_FIXTURES"); file != "" {
		raw, e := json.Marshal(wire)
		must(e)
		must(os.WriteFile(file, raw, 0600))
	}
}
