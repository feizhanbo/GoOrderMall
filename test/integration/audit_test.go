//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"ordersys/internal/bootstrap"
	"ordersys/internal/modules/admin"
	adminapi "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"ordersys/internal/modules/audit"
	auditapi "ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditMQAndHTTP(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	svc, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("q", 32)), f.svc, 15*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	_, e = svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: adminapi.Credentials{Account: "audit_root", Password: "strong-password-123"}})
	if e != nil {
		t.Fatal(e)
	}
	audits, e := audit.New(ctx, f.db.DB, 5*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	var eventID string
	if e = f.db.Get(&eventID, "SELECT event_id FROM outbox_events WHERE event_type='AdminOperationRecorded'"); e != nil {
		t.Fatal(e)
	}
	record, e := outbox.Read(ctx, f.db.DB, time.Second, eventID)
	if e != nil {
		t.Fatal(e)
	}
	mq, queue := broker(t)
	if e = mq.DeclareSubscription(ctx, queue, "audit.operation.recorded.v1"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: f.db.DB, Timeout: time.Second}, Publisher: mq, Owner: "audit-test", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 10, MaxAttempts: 10}
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	// Commit then simulate lost ACK; broker must redeliver without duplicate effect.
	_, e = mq.ConsumeOne(ctx, queue, func(ctx context.Context, e event.Envelope) error {
		if err := audits.Consume(ctx, e); err != nil {
			return err
		}
		return errors.New("test lost ack")
	})
	if e == nil {
		t.Fatal("expected unacked delivery")
	}
	handled, e := mq.ConsumeOne(ctx, queue, audits.Consume)
	if e != nil || !handled {
		t.Fatal("redelivery", handled, e)
	}
	page, e := audits.List(ctx, auditapi.Query{Page: 1, PageSize: 20})
	if e != nil || page.Total != 1 {
		t.Fatal("dedup", page.Total, e)
	}
	// A different event with an injected audit failure must roll back Inbox too.
	second := record.Envelope
	second.EventID = "12345678-1234-4234-8234-123456789012"
	if _, e = f.db.Exec("CREATE TRIGGER reject_audit BEFORE INSERT ON audit_operation_log FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test'"); e != nil {
		t.Fatal(e)
	}
	if e = audits.Consume(ctx, second); e == nil {
		t.Fatal("ignored audit failure")
	}
	var n int
	if e = f.db.Get(&n, "SELECT COUNT(*) FROM inbox_events WHERE event_id=?", second.EventID); e != nil || n != 0 {
		t.Fatal("inbox rollback", n, e)
	}
	if _, e = f.db.Exec("DROP TRIGGER reject_audit"); e != nil {
		t.Fatal(e)
	}
	if e = audits.Consume(ctx, second); e != nil {
		t.Fatal(e)
	}
	bad := second
	bad.Producer = "product"
	if e = audits.Consume(ctx, bad); e == nil {
		t.Fatal("invalid producer")
	}
	fixtures := map[string]json.RawMessage{"Event": mustJSON(t, record.Envelope)}
	resolver, _ := clientip.New(nil)
	engine := gin.New()
	adminhttp.Register(engine, svc, resolver, audits)
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.70:1234"
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	login := request("POST", "/admin/api/v1/auth/login", `{"account":"audit_root","password":"strong-password-123"}`, "")
	if login.Code != 200 {
		t.Fatal("login", login.Code)
	}
	fixtures["Login"] = append([]byte(nil), login.Body.Bytes()...)
	var result struct {
		Data adminapi.Tokens `json:"data"`
	}
	if e = json.Unmarshal(login.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	response := request("GET", "/admin/api/v1/audit-logs?page=1&page_size=20", "", result.Data.AccessToken)
	if response.Code != 200 {
		t.Fatal("query", response.Code)
	}
	fixtures["Audit"] = append([]byte(nil), response.Body.Bytes()...)
	if response = request("GET", "/admin/api/v1/audit-logs?page_size=101", "", result.Data.AccessToken); response.Code != 400 {
		t.Fatal("validation", response.Code)
	}
	if response = request("GET", "/admin/api/v1/audit-logs", "", ""); response.Code != 401 {
		t.Fatal("unauthorized", response.Code)
	}
	refreshed := request("POST", "/admin/api/v1/auth/refresh", `{"refresh_token":"`+result.Data.RefreshToken+`"}`, "")
	if refreshed.Code != 200 {
		t.Fatal("refresh", refreshed.Code)
	}
	fixtures["Refresh"] = append([]byte(nil), refreshed.Body.Bytes()...)
	if response = request("POST", "/admin/api/v1/auth/logout", "", result.Data.AccessToken); response.Code != 200 {
		t.Fatal("logout", response.Code)
	}
	fixtures["Logout"] = append([]byte(nil), response.Body.Bytes()...)
	if response = request("GET", "/admin/api/v1/audit-logs", "", result.Data.AccessToken); response.Code != 401 {
		t.Fatal("revoked", response.Code)
	}
	fixtures["Failure"] = append([]byte(nil), response.Body.Bytes()...)
	if path := os.Getenv("ORDERSYS_ADMIN_FIXTURES"); path != "" {
		if e = os.WriteFile(path, mustJSON(t, fixtures), 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func mustJSON(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestAdminCommandAndStartup(t *testing.T) {
	f := newRisk(t)
	cfg := configuration(t)
	if e := f.db.Get(&cfg.MySQL.Database, "SELECT DATABASE()"); e != nil {
		t.Fatal(e)
	}
	cfg.Auth.Enabled = false
	cfg.Admin.Enabled = true
	cfg.Admin.SigningKey = strings.Repeat("c", 32)
	cfg.Admin.Timeout = 15 * time.Second
	cfg.Risk.HashKey = string(f.key)
	cfg.MySQL.Enabled = true
	cfg.Redis.Enabled = true
	cfg.RabbitMQ.Enabled = false
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	cfg.HTTP.Addr = ln.Addr().String()
	ln.Close()
	b, e := yaml.Marshal(cfg)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "command.yaml")
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	code := bootstrap.AdminCommand(context.Background(), []string{"-config", path, "-operation", "bootstrap", "-account", "command_root"}, &out, func(string) (string, error) { return "strong-password-123", nil })
	if code != 0 {
		t.Fatal("command failed", out.String())
	}
	if strings.Contains(out.String(), "strong-password") {
		t.Fatal("secret output")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bootstrap.RunAPI(ctx, cfg, f.log) }()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	ready := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		resp, e := client.Get("http://" + cfg.HTTP.Addr + "/admin/api/v1/audit-logs")
		if e == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 401 {
				t.Fatal("admin route", resp.StatusCode)
			}
			ready = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case e = <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown")
	}
	if !ready {
		t.Fatal("not ready")
	}
	if _, e = f.db.Exec("RENAME TABLE audit_operation_log TO audit_operation_log_offline"); e != nil {
		t.Fatal(e)
	}
	if e = bootstrap.RunAPI(context.Background(), cfg, f.log); e == nil {
		t.Fatal("missing audit table allowed")
	}
}

func TestAuditWorkerRecovery(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	svc, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("w", 32)), f.svc, 15*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: adminapi.Credentials{Account: "worker_root", Password: "strong-password-123"}}); e != nil {
		t.Fatal(e)
	}
	mq, queue := broker(t)
	cfg := configuration(t)
	if e = f.db.Get(&cfg.MySQL.Database, "SELECT DATABASE()"); e != nil {
		t.Fatal(e)
	}
	cfg.MySQL.Enabled = true
	cfg.Auth.Enabled = false
	cfg.Admin.Enabled = false
	cfg.Tasks.Enabled = false
	cfg.Audit.ConsumerEnabled = true
	cfg.Audit.Queue = queue
	cfg.RabbitMQ.Enabled = true
	cfg.RabbitMQ.Exchange = mq.Exchange
	cfg.RabbitMQ.Poll = 20 * time.Millisecond
	cfg.RabbitMQ.RetryDelay = 20 * time.Millisecond
	// Failed publish against a closed local port retains the committed outbox row.
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := listener.Addr().String()
	listener.Close()
	broken := mq
	broken.URL = "amqp://guest:guest@" + addr + "/"
	relay := outbox.Relay{Leases: outbox.Leases{DB: f.db.DB, Timeout: time.Second}, Publisher: broken, Owner: "audit-outage", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 1, MaxAttempts: 10}
	if e = relay.Once(ctx); e == nil {
		t.Fatal("expected broker outage")
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bootstrap.RunWorker(run, cfg, f.log) }()
	arrived := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		var n int
		if e = f.db.Get(&n, "SELECT COUNT(*) FROM audit_operation_log"); e != nil {
			t.Fatal(e)
		}
		if n == 1 {
			arrived = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case e = <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker shutdown")
	}
	if !arrived {
		t.Fatal("audit not recovered")
	}
}
