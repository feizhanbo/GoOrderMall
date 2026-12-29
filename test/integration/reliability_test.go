//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"ordersys/internal/modules/admin"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"ordersys/internal/modules/audit"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/rabbitmq"
	"ordersys/internal/platform/recovery"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
)

func TestReliability(t *testing.T) {
	p := catalogTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	auth, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 10*time.Second)
	must(e)
	s := recovery.Store{DB: p.db.DB, Timeout: 5 * time.Second}
	recovery.Register(adminhttp.Authenticated(p.http, auth), s, auth)
	st := tasks.Store{DB: p.db.DB, Timeout: 5 * time.Second}
	r := taskRequest()
	r.MaxAttempts = 1
	r.NextRunAt = time.Now().UTC().Add(-time.Hour)
	tx := txStart(t, p.db)
	writer, e := tasks.Bind(tx, time.Second)
	must(e)
	task, _, e := writer.Enqueue(ctx, r)
	must(e)
	must(tx.Commit())
	no := fmt.Sprintf("T%d", task.ID)
	claim := func(kind string) *tasks.Task {
		t.Helper()
		v, e := st.ClaimOne(ctx, kind, "same-owner", time.Minute)
		must(e)
		if v == nil {
			t.Fatal("no claim", kind)
		}
		return v
	}
	old := claim(r.Type)
	path := adminPath + "tasks"
	call := func(token, suffix, body string, key int) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path+suffix, strings.NewReader(body)).WithContext(ctx)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if key > 0 {
			req.Header.Set("Idempotency-Key", fmt.Sprintf("12345678-1234-4234-8234-%012d", key))
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.http.ServeHTTP(w, req)
		return w
	}
	wire := map[string]json.RawMessage{}
	check := func(token, suffix, body string, key, want int) string {
		t.Helper()
		w := call(token, suffix, body, key)
		if w.Code != want {
			t.Fatalf("%s got %d %s want %d", suffix, w.Code, w.Body.String(), want)
		}
		if want < 300 {
			wire[fmt.Sprintf("%s-%d", suffix, want)] = w.Body.Bytes()
		}
		return w.Body.String()
	}
	retry := "/" + no + "/retry"
	check("", "", "", 0, 401)
	check(p.auditor, "", "", 0, 403)
	check(p.operator, "/"+no, "", 0, 403)
	check(p.auditor, retry, why, 1, 403)
	check(p.root, retry, why, 1, 409)
	check(p.root, retry, why, 0, 400)
	check(p.root, retry, `{"reason":"x","reason":"y"}`, 1, 400)
	check(p.root, "?page_size=101", "", 0, 400)
	must(st.Finish(ctx, *old, false, true, time.Second, "retryable"))
	_, e = s.List(ctx, 1, 20, 0, "WORKER")
	must(e)
	if b := check(p.root, "?source=WORKER", "", 0, 200); !strings.Contains(b, "RETRY") || strings.Contains(b, "payload") {
		t.Fatal("failure projection", b)
	}
	check(p.root, "/"+no, "", 0, 200)
	p.exec(t, "CREATE TRIGGER reject_retry BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	check(p.root, retry, why, 1, 503)
	invCount(t, p.riskFixture, "task_retry_authorization", 0)
	invCount(t, p.riskFixture, "worker_tasks WHERE status='FAILED' AND max_attempts=1", 1)
	p.exec(t, "DROP TRIGGER reject_retry")
	var wg sync.WaitGroup
	var w [4]*httptest.ResponseRecorder
	for i := range w {
		wg.Add(1)
		go func(i int) { defer wg.Done(); w[i] = call(p.root, retry, why, 1) }(i)
	}
	wg.Wait()
	accepted := 0
	for _, v := range w {
		if v.Code == 202 {
			accepted++
		} else if v.Code != 200 {
			t.Fatal(v.Code, v.Body.String())
		}
		wire[fmt.Sprintf("retry-%d", v.Code)] = v.Body.Bytes()
	}
	if accepted != 1 {
		t.Fatal(accepted)
	}
	check(p.root, retry, `{"reason":"changed"}`, 1, 409)
	next := claim(r.Type)
	check(p.root, retry, why, 2, 409)
	if next.Key != old.Key || next.BizKey != old.BizKey || next.Attempts != 2 || next.Version <= old.Version {
		t.Fatal("identity lost")
	}
	if !errors.Is(st.Finish(ctx, *old, true, false, time.Second, ""), tasks.ErrLeaseLost) {
		t.Fatal("stale worker")
	}
	must(st.Finish(ctx, *next, false, true, time.Second, "retryable"))
	check(p.root, retry, why, 2, 409)
	check(p.root, retry, why, 1, 200)
	invCount(t, p.riskFixture, "task_retry_authorization", 1)
	var eventID string
	must(p.db.GetContext(ctx, &eventID, "SELECT event_id FROM outbox_events WHERE producer='tasks'"))
	record, e := outbox.Read(ctx, p.db.DB, time.Second, eventID)
	must(e)
	logs, e := audit.New(ctx, p.db.DB, time.Second)
	must(e)
	must(logs.Consume(ctx, record.Envelope))
	must(logs.Consume(ctx, record.Envelope))
	invCount(t, p.riskFixture, "audit_operation_log WHERE module='tasks' AND action='task.retry' AND reason='change'", 1)
	raw, e := json.Marshal(record.Envelope)
	must(e)
	wire["event"] = raw
	if name := os.Getenv("ORDERSYS_REL_FIXTURES"); name != "" {
		data, e := json.Marshal(wire)
		must(e)
		must(os.WriteFile(name, data, 0600))
	}

	// Exercise a real publication lease with a changed automatic retry budget.
	leases := outbox.Leases{DB: p.db.DB, Timeout: time.Second}
	batch, e := leases.Claim(ctx, "relay", time.Minute, 100)
	must(e)
	var failed outbox.Claim
	for _, v := range batch {
		if v.EventID == eventID {
			failed = v
			must(leases.Finish(ctx, v, false, false, time.Second, 1, "publish_failed"))
		}
	}
	if failed.ID == 0 {
		t.Fatal("missing outbox")
	}
	assertPlatformAlert(t, p.db.DB, fmt.Sprintf("O%d", failed.ID), "DEAD")
	out := fmt.Sprintf("/O%d/retry", failed.ID)
	check(p.root, out, why, 3, 202)
	batch, e = leases.Claim(ctx, "relay", time.Minute, 100)
	must(e)
	if len(batch) < 1 || batch[0].EventID != eventID {
		t.Fatal("outbox identity")
	}
	if !errors.Is(leases.Finish(ctx, failed, true, false, time.Second, 10, ""), outbox.ErrLeaseLost) {
		t.Fatal("stale publish")
	}
	must(leases.Finish(ctx, batch[0], false, false, time.Second, 10, "publish_failed"))
	invCount(t, p.riskFixture, "outbox_events WHERE status='DEAD' AND retry_count=2", 1)
	check(p.root, out, why, 4, 409)

	// A crashed manual publisher spends its one grant even if the original
	// retry threshold subsequently increases. A stale completion cannot revive it.
	abandoned := batch[len(batch)-1]
	if abandoned.EventID == eventID {
		t.Fatal("expected retry audit event")
	}
	must(leases.Finish(ctx, abandoned, false, false, time.Second, 1, "publish_failed"))
	second := fmt.Sprintf("/O%d/retry", abandoned.ID)
	check(p.root, second, why, 8, 202)
	again, e := leases.Claim(ctx, "relay", time.Minute, 100)
	must(e)
	if len(again) == 0 || again[0].ID != abandoned.ID {
		t.Fatal("missing second manual publication")
	}
	_, e = p.db.ExecContext(ctx, "UPDATE outbox_events SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3)) WHERE id=?", abandoned.ID)
	must(e)
	expired, e := leases.Claim(ctx, "replacement", time.Minute, 100)
	must(e)
	for _, c := range expired {
		if c.ID == abandoned.ID {
			t.Fatal("manual lease replayed")
		}
	}
	if !errors.Is(leases.Finish(ctx, again[0], true, false, time.Second, 10, ""), outbox.ErrLeaseLost) {
		t.Fatal("stale manual publisher")
	}
	check(p.root, second, why, 9, 409)
	if data := check(p.root, fmt.Sprintf("/O%d", abandoned.ID), "", 0, 200); !strings.Contains(data, "attempts_exhausted") {
		t.Fatal(data)
	}

	client, q := broker(t)
	conn, e := amqp.DialConfig(client.URL, amqp.Config{Dial: amqp.DefaultDial(5 * time.Second)})
	must(e)
	defer conn.Close()
	ch, e := conn.Channel()
	must(e)
	defer ch.Close()
	publish := func() {
		must(ch.PublishWithContext(ctx, client.Exchange, "test.poison", false, false, amqp.Publishing{Body: []byte("private invalid body")}))
	}
	publish()
	publish()
	attempts := 0
	rec := rabbitmq.Recovery{Queue: q, Store: st, MaxAttempts: 2, Delay: time.Millisecond, Handle: func(_ context.Context, m event.Envelope) error {
		attempts++
		if m.EventID != eventID {
			t.Fatal("event changed")
		}
		if attempts < 3 {
			return errors.New("temporary")
		}
		return nil
	}}
	consume := func() {
		t.Helper()
		ok, e := rec.Once(ctx, client)
		must(e)
		if !ok {
			t.Fatal("message missing")
		}
	}
	// Failed persistence must leave the poison message on the broker.
	p.exec(t, "CREATE TRIGGER reject_capture BEFORE INSERT ON worker_tasks FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	if ok, e := rec.Once(ctx, client); !ok || e == nil {
		t.Fatal("ACK before capture")
	}
	p.exec(t, "DROP TRIGGER reject_capture")
	consume()
	consume()
	invCount(t, p.riskFixture, "worker_tasks WHERE last_error='invalid_event' AND status='FAILED'", 1)
	var poison string
	must(p.db.GetContext(ctx, &poison, "SELECT CONCAT('T',id) FROM worker_tasks WHERE last_error='invalid_event'"))
	check(p.root, "/"+poison+"/retry", why, 5, 409)
	must(client.Publish(ctx, "test.recorded", record.Envelope))
	consume()
	must(client.Publish(ctx, "test.recorded", record.Envelope))
	consume()
	if attempts != 1 {
		t.Fatal("delivery bypassed budget")
	}
	reg := rec.Registration()
	msg := claim(reg.Type)
	if msg.Attempts != 2 || reg.Handler(ctx, *msg) == nil {
		t.Fatal("retry missing")
	}
	must(st.Finish(ctx, *msg, false, true, time.Second, "retryable"))
	alertKey := fmt.Sprintf("T%d", msg.ID)
	assertPlatformAlert(t, p.db.DB, alertKey, "FAILED")
	manual := fmt.Sprintf("/T%d/retry", msg.ID)
	check(p.root, manual, why, 6, 202)
	last := claim(reg.Type)
	must(reg.Handler(ctx, *last))
	must(st.Finish(ctx, *last, true, false, time.Second, ""))
	check(p.root, manual, why, 7, 409)
	assertPlatformAlert(t, p.db.DB, alertKey, "")
	assertPlatformAlert(t, p.db.DB, poison, "FAILED")
	if last.Attempts != 3 || attempts != 3 || msg.Key != last.Key {
		t.Fatal("consumer budget")
	}
	// RabbitMQ is at-least-once. Even an ACK lost during teardown must
	// drain without running a fourth business attempt.
	for i := 0; i < 4; i++ {
		ok, e := rec.Once(ctx, client)
		must(e)
		if attempts != 3 {
			t.Fatal("duplicate execution")
		}
		if !ok {
			return
		}
	}
	t.Fatal("queue blocked")
}

// Exercise the exact read-only alert query from the operations guide.
func assertPlatformAlert(t *testing.T, db *sql.DB, key, want string) {
	t.Helper()
	query, err := os.ReadFile("../../docs/validation/REL-004-alerts.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, string(query))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := ""
	for rows.Next() {
		var id, status string
		if err = rows.Scan(&id, &status); err != nil {
			t.Fatal(err)
		}
		if id == key {
			got = status
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("alert %s got %q want %q", key, got, want)
	}
}
