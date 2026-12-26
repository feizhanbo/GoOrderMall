//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/jmoiron/sqlx"
	redis "github.com/redis/go-redis/v9"
	"io"
	"net"
	"net/http/httptest"
	"ordersys/internal/modules/risk"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/risk/application"
	"ordersys/internal/modules/risk/infrastructure"
	riskhttp "ordersys/internal/modules/risk/transport/http"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/migrate"
	redisplatform "ordersys/internal/platform/redis"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Real Lua acceptance remains runnable independently when the MySQL instance is down.
func TestRiskCounterRedis(t *testing.T) {
	ctx := context.Background()
	r, e := redisplatform.Open(ctx, configuration(t).Redis)
	if e != nil {
		t.Fatal(e)
	}
	prefix := "ordersys:risk:counter:" + runID(t) + ":"
	defer r.Close()
	defer func() {
		keys, e := r.Keys(ctx, prefix+"*").Result()
		if e != nil {
			t.Error(e)
		} else if len(keys) > 0 {
			if e = r.Del(ctx, keys...).Err(); e != nil {
				t.Error(e)
			}
		}
	}()
	c := infrastructure.Counter{Client: r, Prefix: prefix}
	h := application.Subjects{IP: "hashed-ip", Account: "hashed-account"}
	in := input("LOGIN")
	in.Account = "alice_01"
	for i := 0; i < 6; i++ {
		code, _, e := c.Check(ctx, in, h, fmt.Sprint(i))
		if e != nil || code != "" {
			t.Fatal(code, e)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, e := c.Record(ctx, in, h, fmt.Sprint(i), false)
			if e != nil || code != "" {
				t.Error(code, e)
			}
		}(i)
	}
	wg.Wait()
	code, wait, e := c.Record(ctx, in, h, "5", true)
	if e != nil || code != "PASSWORD_FAILURE" || wait <= 0 || wait > 15*time.Minute {
		t.Fatal("cooldown priority", code, wait, e)
	}
	ttl := r.PTTL(ctx, prefix+"cool:"+h.Account).Val()
	code, _, e = c.Check(ctx, in, h, "denied")
	if e != nil || code != "PASSWORD_FAILURE" {
		t.Fatal(code, e)
	}
	if r.PTTL(ctx, prefix+"cool:"+h.Account).Val() > ttl {
		t.Fatal("cooldown extended")
	}
	// Independent IP exercises admission cardinality and collision-free same-ms entries.
	h = application.Subjects{IP: "second-ip"}
	in = input("REFRESH")
	var allowed atomic.Int32
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, e := c.Check(ctx, in, h, fmt.Sprint(i))
			if e != nil {
				t.Error(e)
			} else if code == "" {
				allowed.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if allowed.Load() != 30 {
		t.Fatal("quota", allowed.Load())
	}
	h = application.Subjects{IP: "third-ip"}
	in = input("REGISTER")
	for i := 0; i < 10; i++ {
		code, _, e := c.Check(ctx, in, h, fmt.Sprint(i))
		if e != nil || code != "" {
			t.Fatal(code, e)
		}
	}
	code, _, e = c.Check(ctx, in, h, "over")
	if e != nil || code != "REGISTER_IP" {
		t.Fatal(code, e)
	}
	if r.ZCard(ctx, prefix+"ip:"+h.IP).Val() != 10 {
		t.Fatal("partial charge")
	}
	if r.PTTL(ctx, prefix+"register:"+h.IP).Val() <= 0 {
		t.Fatal("missing TTL")
	}
	// Sliding-window cutoff is tested using Redis time and real stored members, no fake client.
	_, e = r.Eval(ctx, `local t=redis.call('TIME');local n=t[1]*1000+math.floor(t[2]/1000);local a=redis.call('ZRANGE',KEYS[1],0,-1);for _,m in ipairs(a) do redis.call('ZADD',KEYS[1],n-3600000,m) end;return 1`, []string{prefix + "register:" + h.IP}).Result()
	if e != nil {
		t.Fatal(e)
	}
	code, _, e = c.Check(ctx, in, h, "after-window")
	if e != nil || code != "" {
		t.Fatal(code, e)
	}
	t.Log("Redis 5 compatible real Lua: concurrent IP limits, register atomicity, password concurrency, cooldown priority, expiry and TTL passed")
}

type riskFixture struct {
	db     *sqlx.DB
	r      *redis.Client
	svc    api.Service
	key    []byte
	prefix string
	log    *logger.Logger
	output *bytes.Buffer
}

func newRisk(t *testing.T) *riskFixture {
	t.Helper()
	db, _ := database(t)
	ctx := context.Background()
	for _, cmd := range []string{"up", "up", "down", "up"} {
		if e := migrate.Run(ctx, db.DB, "../../migrations", cmd, io.Discard); e != nil {
			t.Fatal(e)
		}
	}
	r, e := redisplatform.Open(ctx, configuration(t).Redis)
	if e != nil {
		t.Fatal(e)
	}
	key := make([]byte, 32)
	if _, e = rand.Read(key); e != nil {
		t.Fatal(e)
	}
	f := &riskFixture{db: db, r: r, key: key, prefix: "ordersys:risk:test:" + runID(t) + ":", output: &bytes.Buffer{}}
	f.log = logger.New(f.output, "debug", "risk-test")
	f.svc, e = risk.New(ctx, db.DB, r, key, f.prefix, 2*time.Second, f.log)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		keys, e := r.Keys(ctx, f.prefix+"*").Result()
		if e != nil {
			t.Error("risk key cleanup", e)
		} else if len(keys) > 0 {
			if e = r.Del(ctx, keys...).Err(); e != nil {
				t.Error(e)
			}
		}
		r.Close()
	})
	return f
}
func input(scene string) api.Input {
	return api.Input{Scene: scene, Realm: "USER", IP: "192.0.2.19", RequestID: "risk-test", TraceID: "trace-test"}
}
func (f *riskFixture) check(t *testing.T, in api.Input) api.Decision {
	t.Helper()
	d, e := f.svc.Check(context.Background(), in)
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func login(t *testing.T, f *riskFixture, account string) api.Attempt {
	t.Helper()
	in := input("LOGIN")
	in.Account = account
	d := f.check(t, in)
	if !d.Allowed() {
		t.Fatal("login admission denied", d.Code)
	}
	return d.Attempt
}
func record(t *testing.T, f *riskFixture, a api.Attempt, success bool) api.Decision {
	t.Helper()
	d, e := f.svc.RecordPasswordResult(context.Background(), a, success)
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func keyFor(t *testing.T, f *riskFixture, kind string) string {
	t.Helper()
	keys, e := f.r.Keys(context.Background(), f.prefix+kind+":*").Result()
	if e != nil || len(keys) != 1 {
		t.Fatal("expected one key", kind, len(keys), e)
	}
	return keys[0]
}

func TestRiskRealWindows(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	other, e := risk.New(ctx, f.db.DB, f.r, f.key, f.prefix, 2*time.Second, f.log)
	if e != nil {
		t.Fatal(e)
	}
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			svc := f.svc
			if i%2 == 0 {
				svc = other
			}
			d, e := svc.Check(ctx, input("REFRESH"))
			if e != nil {
				t.Error(e)
			} else if d.Allowed() {
				allowed.Add(1)
			} else if d.Code != "RATE_LIMITED" {
				t.Error(d.Code)
			}
		}(i)
	}
	wg.Wait()
	if allowed.Load() != 30 {
		t.Fatal("concurrent quota", allowed.Load())
	}
	requireCount(t, f.db, "risk_access_log", 20)
	key := keyFor(t, f, "ip")
	n, e := f.r.ZCard(ctx, key).Result()
	if e != nil || n != 30 {
		t.Fatal(n, e)
	}
	ttl := f.r.PTTL(ctx, key).Val()
	d := f.check(t, input("REFRESH"))
	if d.Code != "RATE_LIMITED" || d.RetryAfter <= 0 || d.RetryAfter > time.Minute {
		t.Fatal(d)
	}
	if f.r.PTTL(ctx, key).Val() > ttl {
		t.Fatal("denial renewed TTL")
	}
	// Move the existing real server window exactly to the exclusive lower bound.
	_, e = f.r.Eval(ctx, `local t=redis.call('TIME'); local n=t[1]*1000+math.floor(t[2]/1000); local a=redis.call('ZRANGE',KEYS[1],0,-1); for _,m in ipairs(a) do redis.call('ZADD',KEYS[1],n-60000,m) end; return 1`, []string{key}).Result()
	if e != nil {
		t.Fatal(e)
	}
	if !f.check(t, input("REFRESH")).Allowed() {
		t.Fatal("expired rolling boundary rejected")
	}
	if f.r.ZCard(ctx, key).Val() != 1 {
		t.Fatal("expired members retained")
	}
}
func TestRiskRegistrationAtomicQuota(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if !f.check(t, input("REGISTER")).Allowed() {
			t.Fatal(i)
		}
	}
	ip := keyFor(t, f, "ip")
	reg := keyFor(t, f, "register")
	ttl := f.r.PTTL(ctx, reg).Val()
	if f.check(t, input("REGISTER")).Code != "RATE_LIMITED" {
		t.Fatal("11th registration allowed")
	}
	if f.r.ZCard(ctx, ip).Val() != 10 || f.r.ZCard(ctx, reg).Val() != 10 || f.r.PTTL(ctx, reg).Val() > ttl {
		t.Fatal("partial charge or TTL extension")
	}
	for i := 0; i < 20; i++ {
		if !f.check(t, input("REFRESH")).Allowed() {
			t.Fatal("shared IP quota", i)
		}
	}
	if f.check(t, input("REFRESH")).Allowed() {
		t.Fatal("31st combined request allowed")
	}
	if e := f.r.PExpire(ctx, reg, time.Millisecond).Err(); e != nil {
		t.Fatal(e)
	}
	if e := f.r.PExpire(ctx, ip, time.Millisecond).Err(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(10 * time.Millisecond)
	if !f.check(t, input("REGISTER")).Allowed() {
		t.Fatal("TTL recovery failed")
	}
}
func TestRiskPasswordCooldown(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	pending := login(t, f, "alice_01")
	for i := 0; i < 5; i++ {
		a := login(t, f, "Alice_01")
		d := record(t, f, a, false)
		if !d.Allowed() {
			t.Fatal("fifth failure must remain authentication failure", i)
		}
		if i == 0 {
			if !record(t, f, a, false).Allowed() {
				t.Fatal("duplicate failure changed decision")
			}
		}
	}
	cool := keyFor(t, f, "cool")
	ttl := f.r.PTTL(ctx, cool).Val()
	if record(t, f, pending, true).Code != "RATE_LIMITED" {
		t.Fatal("inflight success removed cooldown")
	}
	in := input("LOGIN")
	in.Account = "alice_01"
	if f.check(t, in).Code != "RATE_LIMITED" {
		t.Fatal("cooldown absent")
	}
	if f.r.PTTL(ctx, cool).Val() > ttl {
		t.Fatal("cooldown extended")
	}
	in.Realm = "ADMIN"
	if !f.check(t, in).Allowed() {
		t.Fatal("realms share account cooldown")
	}
	bad := pending
	bad.Input.Account = "other_01"
	if _, e := f.svc.RecordPasswordResult(ctx, bad, true); !errors.Is(e, api.InvalidInput) {
		t.Fatal("attempt not bound", e)
	}
	if e := f.r.PExpire(ctx, cool, time.Millisecond).Err(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(10 * time.Millisecond)
	if !f.check(t, api.Input{Scene: "LOGIN", Realm: "USER", Account: "alice_01", IP: in.IP, RequestID: in.RequestID}).Allowed() {
		t.Fatal("cooldown not expired")
	}
	// Success clears previous failures, then five new failures are required.
	a := login(t, f, "clean_01")
	record(t, f, a, false)
	b := login(t, f, "clean_01")
	record(t, f, b, true)
	if _, e := f.svc.RecordPasswordResult(ctx, b, false); !errors.Is(e, api.InvalidInput) {
		t.Fatal("conflicting repeat accepted")
	}
	for i := 0; i < 4; i++ {
		record(t, f, login(t, f, "clean_01"), false)
	}
	if !f.check(t, api.Input{Scene: "LOGIN", Realm: "USER", Account: "clean_01", IP: "192.0.2.20", RequestID: "risk-test"}).Allowed() {
		t.Fatal("success failed to clear counters")
	}
	a = login(t, f, "expire_01")
	if e := f.r.Del(ctx, f.prefix+"attempt:"+a.ID).Err(); e != nil {
		t.Fatal(e)
	}
	if _, e := f.svc.RecordPasswordResult(ctx, a, true); !errors.Is(e, api.InvalidInput) {
		t.Fatal("unknown attempt accepted")
	}
}
func TestRiskBlacklistAndPrivacy(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	in := input("LOGIN")
	in.Account = "private_account"
	in.UserID = 42
	in.DeviceID = "DevicePrivate"
	for _, tc := range []struct {
		typ, val, start, end, status string
		blocked                      bool
	}{
		{"IP", in.IP, "UTC_TIMESTAMP(3)", "NULL", "ACTIVE", true},
		{"IP", in.IP, "DATE_ADD(UTC_TIMESTAMP(3),INTERVAL 1 HOUR)", "NULL", "ACTIVE", false},
		{"IP", in.IP, "DATE_SUB(UTC_TIMESTAMP(3),INTERVAL 1 HOUR)", "UTC_TIMESTAMP(3)", "ACTIVE", false},
		{"IP", in.IP, "UTC_TIMESTAMP(3)", "NULL", "INACTIVE", false},
		{"USER", "42", "UTC_TIMESTAMP(3)", "NULL", "ACTIVE", true},
		{"DEVICE", "DevicePrivate", "UTC_TIMESTAMP(3)", "NULL", "ACTIVE", true},
		{"DEVICE", "deviceprivate", "UTC_TIMESTAMP(3)", "NULL", "ACTIVE", false},
	} {
		if _, e := f.db.Exec(`DELETE FROM risk_blacklist`); e != nil {
			t.Fatal(e)
		}
		_, e := f.db.Exec(`INSERT INTO risk_blacklist(subject_type,subject_value,starts_at,expires_at,status) VALUES(?,?,`+tc.start+`,`+tc.end+`,?)`, tc.typ, tc.val, tc.status)
		if e != nil {
			t.Fatal(e)
		}
		d := f.check(t, in)
		if (d.Code == "RISK_REJECTED") != tc.blocked {
			t.Fatal(tc, d)
		}
	}
	var text string
	if e := f.db.Get(&text, `SELECT CONCAT(ip_hash,account_hash,device_hash,reason,request_id,trace_id) FROM risk_access_log LIMIT 1`); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{in.IP, in.Account, in.DeviceID} {
		if strings.Contains(text, raw) || strings.Contains(f.output.String(), raw) {
			t.Fatal("raw subject leaked")
		}
	}
	keys, e := f.r.Keys(ctx, f.prefix+"*").Result()
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range keys {
		if strings.Contains(k, in.Account) || strings.Contains(k, in.IP) {
			t.Fatal("raw key")
		}
	}
	if _, e := f.db.Exec(`UPDATE risk_rule SET status='DISABLED' WHERE rule_code='AUTH_IP'`); e != nil {
		t.Fatal(e)
	}
	if _, e := risk.New(ctx, f.db.DB, f.r, f.key, f.prefix, 2*time.Second, f.log); e == nil {
		t.Fatal("disabled rule loaded")
	}
}
func TestRiskFailuresAndHTTP(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	// No production route is added: compose the actual resolver/service/response in this test.
	resolver, _ := clientip.New(nil)
	handle := func(peer, forward string) int {
		req := httptest.NewRequest("POST", "/test-auth", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", forward)
		ip, e := resolver.Resolve(req)
		if e != nil {
			t.Fatal(e)
		}
		in := input("REFRESH")
		in.IP = ip
		d, e := f.svc.Check(ctx, in)
		w := httptest.NewRecorder()
		if !riskhttp.Reject(w, d, e, "test-http") {
			w.WriteHeader(200)
		}
		if w.Code == 429 && w.Header().Get("Retry-After") == "" {
			t.Fatal("missing retry header")
		}
		return w.Code
	}
	for i := 0; i < 30; i++ {
		if handle("192.0.2.8:1", fmt.Sprintf("203.0.113.%d", i)) != 200 {
			t.Fatal(i)
		}
	}
	if handle("192.0.2.8:1", "203.0.113.99") != 429 {
		t.Fatal("spoof bypassed quota")
	}
	if _, e := f.db.Exec(`INSERT INTO risk_blacklist(subject_type,subject_value,starts_at) VALUES('IP','192.0.2.8',UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	if handle("192.0.2.8:1", "") != 403 {
		t.Fatal("blacklist HTTP")
	}
	if _, e := f.db.Exec(`RENAME TABLE risk_access_log TO risk_access_log_unavailable`); e != nil {
		t.Fatal(e)
	}
	if handle("192.0.2.8:1", "") != 503 {
		t.Fatal("log failure allowed")
	}
	if _, e := f.db.Exec(`RENAME TABLE risk_access_log_unavailable TO risk_access_log`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec(`RENAME TABLE risk_blacklist TO risk_blacklist_unavailable`); e != nil {
		t.Fatal(e)
	}
	if handle("192.0.2.8:1", "") != 503 {
		t.Fatal("read failure allowed")
	}
	if _, e := f.db.Exec(`RENAME TABLE risk_blacklist_unavailable TO risk_blacklist`); e != nil {
		t.Fatal(e)
	}
	// A silent dedicated TCP endpoint causes real Redis read timeout without stopping shared Redis.
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		c, e := ln.Accept()
		if e == nil {
			defer c.Close()
			<-done
		}
	}()
	broken := redis.NewClient(&redis.Options{Addr: ln.Addr().String(), Protocol: 2, MaxRetries: -1, DialTimeout: 50 * time.Millisecond, ReadTimeout: 50 * time.Millisecond, WriteTimeout: 50 * time.Millisecond, ContextTimeoutEnabled: true})
	defer broken.Close()
	svc, e := risk.New(ctx, f.db.DB, broken, f.key, f.prefix, 100*time.Millisecond, f.log)
	if e != nil {
		t.Fatal(e)
	}
	d, e := svc.Check(ctx, input("REFRESH"))
	if !errors.Is(e, api.Unavailable) {
		t.Fatal("Redis timeout did not reject", d, e)
	}
	a := login(t, f, "timeout_01")
	if _, e = svc.RecordPasswordResult(ctx, a, true); !errors.Is(e, api.Unavailable) {
		t.Fatal("result timeout allowed", e)
	}
	if !f.check(t, input("REFRESH")).Allowed() {
		t.Fatal("healthy client recovery")
	}
	if !strings.Contains(f.output.String(), "risk dependency failed") {
		t.Fatal("failure not logged")
	}
}

func TestRiskAdmissionRecoveryAndInvalidContracts(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	for _, in := range []api.Input{
		{Scene: "ORDER", Realm: "USER", IP: "192.0.2.1", RequestID: "test"},
		{Scene: "LOGIN", Realm: "USER", IP: "192.0.2.1", Account: "bad!", RequestID: "test"},
		{Scene: "REFRESH", Realm: "USER", IP: "not-an-ip", RequestID: "test"},
		{Scene: "REGISTER", Realm: "ADMIN", IP: "192.0.2.1", RequestID: "test"},
	} {
		if _, e := f.svc.Check(ctx, in); !errors.Is(e, api.InvalidInput) {
			t.Fatal("invalid admission", e)
		}
	}
	if _, e := risk.New(ctx, f.db.DB, f.r, []byte("short"), f.prefix, time.Second, f.log); e == nil {
		t.Fatal("short secret accepted")
	}
	r, e := redisplatform.Open(ctx, configuration(t).Redis)
	if e != nil {
		t.Fatal(e)
	}
	svc, e := risk.New(ctx, f.db.DB, r, f.key, f.prefix, time.Second, f.log)
	if e != nil {
		t.Fatal(e)
	}
	a := login(t, f, "disconnect_01")
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Check(ctx, input("REFRESH")); !errors.Is(e, api.Unavailable) {
		t.Fatal("disconnection allowed", e)
	}
	if _, e = svc.RecordPasswordResult(ctx, a, true); !errors.Is(e, api.Unavailable) {
		t.Fatal("disconnected password result allowed", e)
	}
	if !record(t, f, a, true).Allowed() {
		t.Fatal("recovery unable to complete original attempt")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = f.svc.Check(cancelled, input("REFRESH")); !errors.Is(e, api.Unavailable) {
		t.Fatal("cancelled IO accepted", e)
	}
	if _, e = f.db.Exec(`DELETE FROM risk_rule WHERE rule_code='REGISTER_IP'`); e != nil {
		t.Fatal(e)
	}
	if _, e = risk.New(ctx, f.db.DB, f.r, f.key, f.prefix, time.Second, f.log); e == nil {
		t.Fatal("missing rule accepted")
	}
	requireCount(t, f.db, "risk_access_log", 0)
}
