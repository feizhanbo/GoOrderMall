//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"ordersys/internal/platform/mysql"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
)

type confirmedPublisher func(context.Context, string, event.Envelope) error

func (p confirmedPublisher) Publish(ctx context.Context, key string, e event.Envelope) error {
	return p(ctx, key, e)
}

func TestRelayBatchFence(t *testing.T) {
	db := recordsDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx := txStart(t, db)
	w, e := outbox.Bind(tx, 3*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	for i := 1; i <= 19; i++ {
		v := envelope()
		v.EventID = fmt.Sprintf("00000000-0000-0000-0000-%012d", i)
		if e = w.Append(ctx, outbox.Record{Envelope: v, RoutingKey: "test.recorded"}); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	calls := 0
	pub := confirmedPublisher(func(ctx context.Context, key string, v event.Envelope) error {
		calls++
		if calls == 1 {
			_, err := db.ExecContext(ctx, "UPDATE outbox_events SET claim_version=claim_version+1,locked_by='replacement' WHERE event_id=?", v.EventID)
			if err != nil {
				t.Fatal(err)
			}
		}
		if calls == 18 {
			return errors.New("missing confirmation")
		}
		return nil
	})
	r := outbox.Relay{Leases: outbox.Leases{DB: db.DB, Timeout: 3 * time.Second}, Owner: "batch", Lease: time.Minute, RetryDelay: time.Second, Batch: 19, MaxAttempts: 3, Publisher: pub}
	if e = r.Once(ctx); !errors.Is(e, outbox.ErrLeaseLost) || calls != 19 {
		t.Fatalf("publish %d: %v", calls, e)
	}
	requireCount(t, db, "outbox_events WHERE status='PUBLISHED' AND locked_by IS NULL AND published_at IS NOT NULL", 17)
	requireCount(t, db, "outbox_events WHERE status='PUBLISHING' AND locked_by='replacement' AND claim_version=2", 1)
	requireCount(t, db, "outbox_events WHERE status='RETRY_WAIT' AND retry_count=1", 1)
}

func TestSeckillSQLPath(t *testing.T) {
	_, cfg := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, e := mysql.OpenText(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.ExecContext(ctx, "CREATE TABLE scalar_probe(id BIGINT UNSIGNED PRIMARY KEY, body JSON, digest VARBINARY(16), value_text VARCHAR(128)) ENGINE=InnoDB")
	if e != nil {
		t.Fatal(e)
	}
	id := ^uint64(0)
	raw := []byte(`{"attribute":"茶"}`)
	binary := []byte{0, 255, 39, 92}
	_, e = db.ExecContext(ctx, "INSERT INTO scalar_probe VALUES(?,?,?,NULL)", id, raw, binary)
	if e != nil {
		t.Fatal(e)
	}
	text := "茶🍵'\\?\x00"
	_, e = db.ExecContext(ctx, "UPDATE scalar_probe SET value_text=? WHERE id=?", text, id)
	if e != nil {
		t.Fatal(e)
	}
	var got, digest, attr string
	e = db.QueryRowContext(ctx, "SELECT value_text,digest,JSON_UNQUOTE(JSON_EXTRACT(body,'$.attribute')) FROM scalar_probe WHERE id=? AND value_text=?", id, text).Scan(&got, &digest, &attr)
	if e != nil || got != text || attr != "茶" || digest != string(binary) {
		t.Fatalf("roundtrip mismatch: %v", e)
	}
}
