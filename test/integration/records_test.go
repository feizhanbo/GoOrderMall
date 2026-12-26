//go:build integration

package integration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"github.com/jmoiron/sqlx"
	"io"
	"ordersys/internal/platform/idempotency"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strings"
	"testing"
	"time"
)

func recordsDB(t *testing.T) *sqlx.DB {
	t.Helper()
	db, _ := database(t)
	for _, c := range []string{"up", "up", "down", "up"} {
		if err := migrate.Run(context.Background(), db.DB, "../../migrations", c, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`CREATE TABLE effects (business_key VARBINARY(512) PRIMARY KEY, n INT NOT NULL) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	return db
}
func request(key string) idempotency.Request {
	return idempotency.Request{Key: idempotency.Key{Scope: "test", Value: key}, Hash: sha256.Sum256([]byte("request")), Anchor: idempotency.Result{Code: "PROCESSING", Body: []byte(`{"business_no":"test-1"}`)}, ExpiresAt: time.Date(2020, 1, 1, 0, 0, 0, 123000000, time.UTC)}
}
func envelope() event.Envelope {
	return event.Envelope{EventID: "00000000-0000-0000-0000-000000000001", EventType: "TestRecorded", EventVersion: 1, OccurredAt: contract.Timestamp{Time: time.Date(2026, 11, 12, 0, 0, 0, 123000000, time.UTC)}, Producer: "test", AggregateType: "fixture", AggregateID: "18446744073709551615", Payload: []byte(`{"integer":18446744073709551615}`)}
}
func txStart(t *testing.T, db *sqlx.DB) *sql.Tx {
	t.Helper()
	tx, e := db.BeginTx(context.Background(), nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}
func requireCount(t *testing.T, db *sqlx.DB, table string, want int) {
	t.Helper()
	var n int
	if e := db.Get(&n, "SELECT COUNT(*) FROM "+table); e != nil || n != want {
		t.Fatalf("%s count=%d want=%d err=%v", table, n, want, e)
	}
}
func TestRecordAtomicityAndRecovery(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	r := request("atomic")
	for _, commit := range []bool{false, true} {
		tx := txStart(t, db)
		s, e := idempotency.Bind(tx, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		got, fresh, e := s.Acquire(ctx, r)
		if e != nil || !fresh || got.Status != idempotency.InProgress {
			t.Fatal(got, fresh, e)
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO effects VALUES('one',1)`); e != nil {
			t.Fatal(e)
		}
		w, e := outbox.Bind(tx, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		v := ^uint64(0)
		if e = w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test.recorded", AggregateVersion: &v}); e != nil {
			t.Fatal(e)
		}
		result := idempotency.Result{Code: "OK", Body: []byte(`{"id":"one","n":18446744073709551615}`)}
		if e = s.Complete(ctx, r.Key, r.Hash, result); e != nil {
			t.Fatal(e)
		}
		if e = s.Complete(ctx, r.Key, r.Hash, result); e != nil {
			t.Fatal("identical complete replay", e)
		}
		if commit {
			e = tx.Commit()
		} else {
			e = tx.Rollback()
		}
		if e != nil {
			t.Fatal(e)
		}
		want := 0
		if commit {
			want = 1
		}
		for _, table := range []string{"effects", "idempotent_records", "outbox_events"} {
			requireCount(t, db, table, want)
		}
		if e = w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test"}); !errors.Is(e, sql.ErrTxDone) {
			t.Fatalf("writer reused after end: %v", e)
		}
	}
	stored, e := outbox.Read(ctx, db.DB, time.Second, envelope().EventID)
	if e != nil || !strings.Contains(string(stored.Envelope.Payload), "18446744073709551615") || stored.AggregateVersion == nil || *stored.AggregateVersion != ^uint64(0) || !stored.Envelope.OccurredAt.Equal(envelope().OccurredAt.Time) {
		t.Fatal(stored, e)
	}
	got, e := idempotency.Read(ctx, db.DB, time.Second, r.Key)
	if e != nil || got.Status != idempotency.Completed {
		t.Fatal(got, e)
	}
	tx := txStart(t, db)
	s, _ := idempotency.Bind(tx, time.Second)
	_, fresh, e := s.Acquire(ctx, r)
	if e != nil || fresh {
		t.Fatal("expired record was reacquired", fresh, e)
	}
	changed := r
	changed.Hash = sha256.Sum256([]byte("other"))
	_, _, e = s.Acquire(ctx, changed)
	status, _ := contract.ErrorResponse(e, "test", time.Now())
	if status != 409 {
		t.Fatal("conflict mapping", e, status)
	}
	if e = s.Complete(ctx, r.Key, r.Hash, idempotency.Result{Code: "OK", Body: []byte(`{"different":true}`)}); !errors.Is(e, idempotency.ErrState) {
		t.Fatal("terminal overwritten", e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	// Explicit test-only cleanup does not remove the business uniqueness guarantee.
	if _, e = db.Exec(`DELETE FROM idempotent_records`); e != nil {
		t.Fatal(e)
	}
	tx = txStart(t, db)
	s, _ = idempotency.Bind(tx, time.Second)
	_, fresh, e = s.Acquire(ctx, r)
	if e != nil || !fresh {
		t.Fatal(e)
	}
	if _, e = tx.Exec(`INSERT INTO effects VALUES('one',1)`); e == nil {
		t.Fatal("business unique constraint lost")
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	requireCount(t, db, "idempotent_records", 0)
	requireCount(t, db, "effects", 1)
}
func TestRecordExactKeysAndAnchor(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	for _, key := range []string{"A", "a", "é", "e", "key", "key ", strings.Repeat("界", 128)} {
		tx := txStart(t, db)
		s, _ := idempotency.Bind(tx, time.Second)
		r := request(key)
		_, fresh, e := s.Acquire(ctx, r)
		if e != nil || !fresh {
			t.Fatal(key, fresh, e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	tx := txStart(t, db)
	s, _ := idempotency.Bind(tx, time.Second)
	r := request("A")
	r.Key.Scope = "another"
	_, fresh, e := s.Acquire(ctx, r)
	if e != nil || !fresh {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	requireCount(t, db, "idempotent_records", 8)
	got, e := idempotency.Read(ctx, db.DB, time.Second, request("A").Key)
	if e != nil || got.Status != idempotency.InProgress || !strings.Contains(string(got.Result.Body), "test-1") {
		t.Fatal(got, e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, e = idempotency.Read(canceled, db.DB, time.Second, r.Key)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestInboxRollbackAndReplay(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	failure := errors.New("test failure")
	for _, fail := range []bool{true, false, false} {
		tx := txStart(t, db)
		s, e := inbox.Bind(tx, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		executed, e := s.Process(ctx, "consumer", envelope(), func(ctx context.Context) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO effects VALUES('inbox',1)`); err != nil {
				return err
			}
			if fail {
				return failure
			}
			return nil
		})
		if fail {
			if !errors.Is(e, failure) {
				t.Fatal(e)
			}
			if e = tx.Rollback(); e != nil {
				t.Fatal(e)
			}
			requireCount(t, db, "effects", 0)
			requireCount(t, db, "inbox_events", 0)
		} else {
			if e != nil {
				t.Fatal(executed, e)
			}
			if e = tx.Commit(); e != nil {
				t.Fatal(e)
			}
			requireCount(t, db, "effects", 1)
			requireCount(t, db, "inbox_events", 1)
		}
	}
	tx := txStart(t, db)
	s, _ := inbox.Bind(tx, time.Second)
	ran, e := s.Process(ctx, "second", envelope(), func(ctx context.Context) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO effects VALUES('second',1)`)
		return e
	})
	if e != nil || !ran {
		t.Fatal(ran, e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	requireCount(t, db, "effects", 2)
}
func TestRecordConcurrentAcquire(t *testing.T) {
	db := recordsDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	results := make(chan error, 8)
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			<-start
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				results <- e
				return
			}
			defer tx.Rollback()
			s, e := idempotency.Bind(tx, 10*time.Second)
			if e != nil {
				results <- e
				return
			}
			r := request("race")
			_, fresh, e := s.Acquire(ctx, r)
			if e == nil && fresh {
				_, e = tx.ExecContext(ctx, `INSERT INTO effects VALUES('race',1)`)
				if e == nil {
					e = s.Complete(ctx, r.Key, r.Hash, idempotency.Result{Code: "OK", Body: []byte(`{"done":true}`)})
				}
			}
			if e == nil {
				e = tx.Commit()
			}
			results <- e
		}()
	}
	close(start)
	for i := 0; i < 8; i++ {
		if e := <-results; e != nil {
			t.Fatal(fmt.Errorf("concurrent acquire: %w", e))
		}
	}
	requireCount(t, db, "effects", 1)
	requireCount(t, db, "idempotent_records", 1)
}

func TestRecordFailureBoundaries(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	r := request("locked")
	first := txStart(t, db)
	s, _ := idempotency.Bind(first, time.Second)
	if _, _, e := s.Acquire(ctx, r); e != nil {
		t.Fatal(e)
	}
	second := txStart(t, db)
	other, _ := idempotency.Bind(second, 50*time.Millisecond)
	if _, _, e := other.Acquire(ctx, r); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("lock must honor deadline", e)
	}
	_ = second.Rollback()
	if e := first.Rollback(); e != nil {
		t.Fatal(e)
	}
	tx := txStart(t, db)
	s, _ = idempotency.Bind(tx, time.Second)
	if _, fresh, e := s.Acquire(ctx, r); e != nil || !fresh {
		t.Fatal("rollback must release claim", fresh, e)
	}
	if _, e := tx.Exec(`INSERT INTO effects VALUES('trigger',1)`); e != nil {
		t.Fatal(e)
	}
	w, _ := outbox.Bind(tx, time.Second)
	if e := w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test"}); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`UPDATE outbox_events SET event_version=0`, `UPDATE outbox_events SET status='INVALID'`, `UPDATE outbox_events SET status='PUBLISHING'`} {
		if _, e := tx.Exec(q); e == nil {
			t.Fatal("update trigger accepted", q)
		}
	}
	if e := tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	requireCount(t, db, "effects", 0)
	requireCount(t, db, "outbox_events", 0)
	requireCount(t, db, "idempotent_records", 0)
	for _, extra := range []string{"0,'NEW'", "1,'INVALID'", "1,'PUBLISHING'"} {
		q := `INSERT INTO outbox_events(event_id,event_type,producer,occurred_at,aggregate_type,aggregate_id,routing_key,payload,event_version,status) VALUES('00000000-0000-0000-0000-000000000002','test','test',UTC_TIMESTAMP(3),'test','1','test','{}',` + extra + `)`
		if _, e := db.Exec(q); e == nil {
			t.Fatal("insert trigger accepted")
		}
	}
	requireCount(t, db, "outbox_events", 0)
}
func TestInboxConcurrentAndUnsafeState(t *testing.T) {
	db := recordsDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 8)
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			<-start
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				done <- e
				return
			}
			defer tx.Rollback()
			s, e := inbox.Bind(tx, 10*time.Second)
			if e == nil {
				_, e = s.Process(ctx, "concurrent", envelope(), func(ctx context.Context) error {
					_, e := tx.ExecContext(ctx, `INSERT INTO effects VALUES('consume',1)`)
					return e
				})
			}
			if e == nil {
				e = tx.Commit()
			}
			done <- e
		}()
	}
	close(start)
	for i := 0; i < 8; i++ {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	requireCount(t, db, "effects", 1)
	requireCount(t, db, "inbox_events", 1)
	if _, e := db.Exec(`UPDATE inbox_events SET status='PROCESSING'`); e != nil {
		t.Fatal(e)
	}
	tx := txStart(t, db)
	s, _ := inbox.Bind(tx, time.Second)
	called := false
	_, e := s.Process(ctx, "concurrent", envelope(), func(context.Context) error { called = true; return nil })
	if !errors.Is(e, inbox.ErrState) || called {
		t.Fatal("unsafe state treated as complete", called, e)
	}
}
