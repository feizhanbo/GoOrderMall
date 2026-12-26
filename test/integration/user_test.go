//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"net"
	"net/http"
	"net/http/httptest"
	"ordersys/internal/bootstrap"
	riskmodule "ordersys/internal/modules/risk"
	"ordersys/internal/modules/user"
	"ordersys/internal/modules/user/api"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/clientip"
	redisplatform "ordersys/internal/platform/redis"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type userFixture struct {
	*riskFixture
	service api.Service
	router  *gin.Engine
	key     []byte
}

func newUser(t *testing.T) *userFixture {
	t.Helper()
	f := newRisk(t)
	key := []byte(strings.Repeat("u", 32))
	svc, e := user.New(context.Background(), f.db.DB, key, f.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	resolver, _ := clientip.New(nil)
	userhttp.Register(r, svc, resolver)
	return &userFixture{f, svc, r, key}
}
func meta() api.Meta {
	return api.Meta{IP: "192.0.2.31", RequestID: "user-test", TraceID: "trace-user"}
}
func creds(name string) api.Credentials {
	return api.Credentials{Account: name, Password: "PrivatePassword123"}
}
func (f *userFixture) register(t *testing.T, name string) api.User {
	t.Helper()
	u, e := f.service.Register(context.Background(), creds(name), meta())
	if e != nil {
		t.Fatal(e)
	}
	return u
}
func (f *userFixture) login(t *testing.T, name string) api.Tokens {
	t.Helper()
	v, e := f.service.Login(context.Background(), creds(name), meta())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func code(e error) string {
	var f *api.Fault
	if errors.As(e, &f) {
		return f.Code
	}
	if e != nil {
		return "unexpected"
	}
	return ""
}
func (f *userFixture) request(method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.31:123"
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}
func data(t *testing.T, w *httptest.ResponseRecorder, v interface{}) {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &envelope); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal(envelope.Data, v); e != nil {
		t.Fatal(e)
	}
}
func TestUserHTTPAndProfile(t *testing.T) {
	f := newUser(t)
	fixtures := map[string]json.RawMessage{}
	reg := f.request("POST", "/api/v1/auth/register", `{"account":"Alice_01","password":"PrivatePassword123"}`, "")
	if reg.Code != 201 {
		t.Fatal(reg.Code, reg.Body.String())
	}
	fixtures["Register"] = append([]byte(nil), reg.Body.Bytes()...)
	var u api.User
	data(t, reg, &u)
	if u.Username != "alice_01" || u.Nickname != nil || u.AvatarURL != nil {
		t.Fatal(u)
	}
	requireCount(t, f.db, "user_session", 0)
	login := f.request("POST", "/api/v1/auth/login", `{"account":"ALICE_01","password":"PrivatePassword123"}`, "")
	if login.Code != 200 || login.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(login.Code)
	}
	fixtures["Login"] = append([]byte(nil), login.Body.Bytes()...)
	var tokens api.Tokens
	data(t, login, &tokens)
	profile := f.request("GET", "/api/v1/users/me", "", tokens.AccessToken)
	if profile.Code != 200 {
		t.Fatal(profile.Code)
	}
	fixtures["Profile"] = append([]byte(nil), profile.Body.Bytes()...)
	for _, body := range []string{`{"nickname":"昵称","avatar_url":"https://example.com/a"}`, `{"nickname":"昵称"}`, `{"nickname":null}`, `{"avatar_url":null}`} {
		w := f.request("PATCH", "/api/v1/users/me", body, tokens.AccessToken)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		fixtures["Patch"] = append([]byte(nil), w.Body.Bytes()...)
	}
	for _, body := range []string{`{}`, `{"status":"DISABLED"}`, `{"user_id":"2"}`, `{"points":1}`, `{"level":2}`, `{"username":"other"}`, `{"nickname":1}`, `{"avatar_url":"http://example.com"}`, `{"nickname":"a","nickname":"b"}`, `null`, `{"nickname":"a"} {}`} {
		w := f.request("PATCH", "/api/v1/users/me", body, tokens.AccessToken)
		if w.Code != 400 {
			t.Fatal("bad patch accepted", body, w.Code)
		}
	}
	refreshBody, _ := json.Marshal(map[string]string{"refresh_token": tokens.RefreshToken})
	fresh := f.request("POST", "/api/v1/auth/refresh", string(refreshBody), "")
	if fresh.Code != 200 {
		t.Fatal(fresh.Code, fresh.Body.String())
	}
	fixtures["Refresh"] = append([]byte(nil), fresh.Body.Bytes()...)
	var next api.Tokens
	data(t, fresh, &next)
	out := f.request("POST", "/api/v1/auth/logout", "", next.AccessToken)
	if out.Code != 200 {
		t.Fatal(out.Code)
	}
	fixtures["Logout"] = append([]byte(nil), out.Body.Bytes()...)
	denied := f.request("GET", "/api/v1/users/me", "", next.AccessToken)
	if denied.Code != 401 {
		t.Fatal(denied.Code)
	}
	fixtures["Failure"] = append([]byte(nil), denied.Body.Bytes()...)
	var hash string
	if e := f.db.Get(&hash, "SELECT password_hash FROM user_user WHERE id=?", u.ID); e != nil {
		t.Fatal(e)
	}
	if hash == creds("").Password || bcrypt.CompareHashAndPassword([]byte(hash), []byte(creds("").Password)) != nil {
		t.Fatal("password storage")
	}
	cost, e := bcrypt.Cost([]byte(hash))
	if e != nil || cost != 12 {
		t.Fatal(cost, e)
	}
	if strings.Contains(f.output.String(), creds("").Password) || strings.Contains(f.output.String(), tokens.RefreshToken) {
		t.Fatal("credential log leak")
	}
	if file := os.Getenv("ORDERSYS_USER_FIXTURES"); file != "" {
		b, e := json.Marshal(fixtures)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(file, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func TestUserConcurrentRegistrationAndIsolation(t *testing.T) {
	f := newUser(t)
	var wg sync.WaitGroup
	results := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "alice_01"
			if i%2 == 0 {
				name = "Alice_01"
			}
			_, e := f.service.Register(context.Background(), creds(name), meta())
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	success := 0
	for e := range results {
		if e == nil {
			success++
		} else if code(e) != "CONFLICT" {
			t.Fatal(e)
		}
	}
	if success != 1 {
		t.Fatal(success)
	}
	requireCount(t, f.db, "user_user", 1)
	alice := f.login(t, "alice_01")
	bob := f.register(t, "bob_01")
	b := f.login(t, "bob_01")
	id, e := f.service.ResolveSession(context.Background(), alice.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	bid, e := f.service.ResolveSession(context.Background(), b.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	id.UserID = bid.UserID
	if _, e = f.service.Profile(context.Background(), id); code(e) != "UNAUTHORIZED" {
		t.Fatal("cross user", e)
	}
	if _, e = f.db.Exec("UPDATE user_user SET deleted_at=UTC_TIMESTAMP(3) WHERE id=?", bob.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.Register(context.Background(), creds("BOB_01"), meta()); code(e) != "CONFLICT" {
		t.Fatal("deleted username reused", e)
	}
}
func TestUserRefreshConcurrencyAndRevocation(t *testing.T) {
	f := newUser(t)
	f.register(t, "alice_01")
	a := f.login(t, "alice_01")
	other := f.login(t, "alice_01")
	ctx := context.Background()
	var wg sync.WaitGroup
	success := make(chan api.Tokens, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := f.service.Refresh(ctx, a.RefreshToken, meta())
			if e != nil {
				errs <- e
			} else {
				success <- v
			}
		}()
	}
	wg.Wait()
	close(success)
	close(errs)
	if len(success) != 1 || len(errs) != 1 {
		t.Fatal("refresh fork", len(success), len(errs))
	}
	for e := range errs {
		if code(e) != "UNAUTHORIZED" {
			t.Fatal(e)
		}
	}
	for v := range success {
		if _, e := f.service.ResolveSession(ctx, v.AccessToken); code(e) != "UNAUTHORIZED" {
			t.Fatal("new token survived replay", e)
		}
	}
	if _, e := f.service.ResolveSession(ctx, a.AccessToken); code(e) != "UNAUTHORIZED" {
		t.Fatal(e)
	}
	id, e := f.service.ResolveSession(ctx, other.AccessToken)
	if e != nil {
		t.Fatal("other device revoked", e)
	}
	if _, e = f.service.Refresh(ctx, strings.Repeat("A", 43), meta()); code(e) != "UNAUTHORIZED" {
		t.Fatal(e)
	}
	if _, e = f.service.ResolveSession(ctx, other.AccessToken); e != nil {
		t.Fatal(e)
	}
	if e = f.service.Logout(ctx, id); e != nil {
		t.Fatal(e)
	}
	if e = f.service.Logout(ctx, id); code(e) != "UNAUTHORIZED" {
		t.Fatal("repeat logout", e)
	}
}
func TestUserRefreshRollbackAndDeadline(t *testing.T) {
	f := newUser(t)
	f.register(t, "alice_01")
	v := f.login(t, "alice_01")
	ctx := context.Background()
	if _, e := f.db.Exec(`CREATE TRIGGER reject_refresh BEFORE INSERT ON user_refresh_token FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test failure'`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.Refresh(ctx, v.RefreshToken, meta()); code(e) != "SYSTEM_BUSY" {
		t.Fatal(e)
	}
	var used int
	if e := f.db.Get(&used, "SELECT COUNT(*) FROM user_refresh_token WHERE used_at IS NOT NULL"); e != nil || used != 0 {
		t.Fatal("old token consumed on rollback", used, e)
	}
	if _, e := f.db.Exec("DROP TRIGGER reject_refresh"); e != nil {
		t.Fatal(e)
	}
	next, e := f.service.Refresh(ctx, v.RefreshToken, meta())
	if e != nil {
		t.Fatal("retry after rollback", e)
	}
	id, e := f.service.ResolveSession(ctx, next.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec("UPDATE user_session SET expires_at=DATE_ADD(UTC_TIMESTAMP(3),INTERVAL 3 SECOND) WHERE id=?", id.SessionID); e != nil {
		t.Fatal(e)
	}
	last, e := f.service.Refresh(ctx, next.RefreshToken, meta())
	if e != nil || last.ExpiresIn < 1 || last.ExpiresIn > 3 {
		t.Fatal(last.ExpiresIn, e)
	}
	if _, e = f.db.Exec("UPDATE user_session SET expires_at=DATE_ADD(UTC_TIMESTAMP(3),INTERVAL 500000 MICROSECOND) WHERE id=?", id.SessionID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.Refresh(ctx, last.RefreshToken, meta()); code(e) != "UNAUTHORIZED" {
		t.Fatal("sub-second life accepted", e)
	}
}
func TestUserDisableAndSessionRaces(t *testing.T) {
	f := newUser(t)
	u := f.register(t, "alice_01")
	id, _ := strconv.ParseUint(string(u.ID), 10, 64)
	v := f.login(t, "alice_01")
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(3)
	errs := make(chan error, 3)
	go func() { defer wg.Done(); errs <- f.service.SetStatus(ctx, id, "DISABLED") }()
	go func() { defer wg.Done(); _, e := f.service.Login(ctx, creds("alice_01"), meta()); errs <- e }()
	go func() { defer wg.Done(); _, e := f.service.Refresh(ctx, v.RefreshToken, meta()); errs <- e }()
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil && code(e) != "UNAUTHORIZED" {
			t.Fatal(e)
		}
	}
	var active int
	if e := f.db.Get(&active, "SELECT COUNT(*) FROM user_session WHERE user_id=? AND revoked_at IS NULL", id); e != nil || active != 0 {
		t.Fatal(active, e)
	}
	if _, e := f.service.ResolveSession(ctx, v.AccessToken); code(e) != "UNAUTHORIZED" {
		t.Fatal(e)
	}
	if e := f.service.SetStatus(ctx, id, "NORMAL"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.ResolveSession(ctx, v.AccessToken); code(e) != "UNAUTHORIZED" {
		t.Fatal("restored old token", e)
	}
	fresh := f.login(t, "alice_01")
	if e := f.service.SetStatus(ctx, id, "LOCKED"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.ResolveSession(ctx, fresh.AccessToken); code(e) != "UNAUTHORIZED" {
		t.Fatal(e)
	}
}
func TestUserRealRiskAndFailureBoundaries(t *testing.T) {
	f := newUser(t)
	f.register(t, "alice_01")
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		c := creds("alice_01")
		c.Password = "WrongPassword123"
		if _, e := f.service.Login(ctx, c, meta()); code(e) != "UNAUTHORIZED" {
			t.Fatal(i, e)
		}
	}
	if _, e := f.service.Login(ctx, creds("alice_01"), meta()); code(e) != "RATE_LIMITED" {
		t.Fatal("cooldown bypass", e)
	}
	for i := 0; i < 5; i++ {
		if _, e := f.service.Login(ctx, creds("unknown_01"), meta()); code(e) != "UNAUTHORIZED" {
			t.Fatal("account enumeration", e)
		}
	}
	if _, e := f.service.Login(ctx, creds("unknown_01"), meta()); code(e) != "RATE_LIMITED" {
		t.Fatal(e)
	}
	if _, e := f.db.Exec(`INSERT INTO risk_blacklist(subject_type,subject_value,starts_at) VALUES('IP','192.0.2.31',UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	w := f.request("POST", "/api/v1/auth/register", `{"account":"blocked_01","password":"PrivatePassword123"}`, "")
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	if _, e := f.db.Exec("DELETE FROM risk_blacklist"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec("RENAME TABLE risk_access_log TO risk_access_log_down"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.Login(ctx, creds("alice_01"), meta()); code(e) != "SYSTEM_BUSY" {
		t.Fatal("log failure allowed", e)
	}
	if _, e := f.db.Exec("RENAME TABLE risk_access_log_down TO risk_access_log"); e != nil {
		t.Fatal(e)
	}
	// Closing this fixture's Redis client does not stop the shared instance.
	r2, e := redisplatform.Open(ctx, configuration(t).Redis)
	if e != nil {
		t.Fatal(e)
	}
	rs, e := riskmodule.New(ctx, f.db.DB, r2, f.riskFixture.key, f.prefix, time.Second, f.log)
	if e != nil {
		t.Fatal(e)
	}
	offline, e := user.New(ctx, f.db.DB, f.key, rs, 5*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	if e = r2.Close(); e != nil {
		t.Fatal(e)
	}
	for _, scene := range []string{"register", "login", "refresh"} {
		var e error
		switch scene {
		case "register":
			_, e = offline.Register(ctx, creds("outage_01"), meta())
		case "login":
			_, e = offline.Login(ctx, creds("alice_01"), meta())
		case "refresh":
			_, e = offline.Refresh(ctx, strings.Repeat("A", 43), meta())
		}
		if code(e) != "SYSTEM_BUSY" {
			t.Fatal(scene, e)
		}
	}
	requireCount(t, f.db, "user_user", 1)
	requireCount(t, f.db, "user_session", 0)

}

func TestUserStartupAndDatabaseOutage(t *testing.T) {
	f := newUser(t)
	ctx := context.Background()
	cfg := configuration(t)
	if e := f.db.Get(&cfg.MySQL.Database, "SELECT DATABASE()"); e != nil {
		t.Fatal(e)
	}
	cfg.MySQL.Enabled = true
	cfg.Redis.Enabled = true
	cfg.RabbitMQ.Enabled = false
	cfg.Auth.Enabled = true
	cfg.Auth.SigningKey = string(f.key)
	cfg.Auth.Timeout = 5 * time.Second
	cfg.Risk.HashKey = string(f.riskFixture.key)
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	cfg.HTTP.Addr = ln.Addr().String()
	ln.Close()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bootstrap.RunAPI(run, cfg, f.log) }()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(8 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		select {
		case e := <-done:
			t.Fatal("API terminated", e)
		default:
		}
		resp, e := client.Get("http://" + cfg.HTTP.Addr + "/ready")
		if e == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatal("auth API never ready")
	}
	resp, e := client.Get("http://" + cfg.HTTP.Addr + "/api/v1/users/me")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("route not composed", resp.StatusCode)
	}
	cancel()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("API did not stop")
	}
	f.register(t, "alice_01")
	v := f.login(t, "alice_01")
	if _, e = f.db.Exec("RENAME TABLE user_refresh_token TO user_refresh_token_down"); e != nil {
		t.Fatal(e)
	}
	if _, e = user.New(ctx, f.db.DB, f.key, f.svc, time.Second); code(e) != "SYSTEM_BUSY" {
		t.Fatal("missing schema accepted", e)
	}
	if _, e = f.service.Refresh(ctx, v.RefreshToken, meta()); code(e) != "SYSTEM_BUSY" {
		t.Fatal("database failure allowed", e)
	}
	// Full production composition must fail before binding when auth schema is absent.
	if e = bootstrap.RunAPI(ctx, cfg, f.log); code(e) != "SYSTEM_BUSY" {
		t.Fatal("startup without migration", e)
	}
	if _, e = f.db.Exec("RENAME TABLE user_refresh_token_down TO user_refresh_token"); e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec("RENAME TABLE user_user TO user_user_down"); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.ResolveSession(ctx, v.AccessToken); code(e) != "SYSTEM_BUSY" {
		t.Fatal("identity DB unavailable allowed", e)
	}
	if _, e = f.db.Exec("RENAME TABLE user_user_down TO user_user"); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.ResolveSession(ctx, v.AccessToken); e != nil {
		t.Fatal("DB recovery", e)
	}
}
