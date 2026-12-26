//go:build integration

package integration

import (
	"context"
	"errors"
	"io"
	"ordersys/internal/bootstrap"
	"ordersys/internal/platform/idempotency"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"sync/atomic"
	"testing"
	"time"
)

func TestS0DurableTaskMessageChain(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	client, queue := broker(t)
	tx := txStart(t, db)
	idem, _ := idempotency.Bind(tx, time.Second)
	request := request("s0")
	if _, fresh, e := idem.Acquire(ctx, request); e != nil || !fresh {
		t.Fatal(e)
	}
	if _, e := tx.Exec(`INSERT INTO effects VALUES('accepted',1)`); e != nil {
		t.Fatal(e)
	}
	w, _ := tasks.Bind(tx, time.Second)
	r := taskRequest()
	r.Type = "produce"
	r.MaxAttempts = 3
	if _, _, e := w.Enqueue(ctx, r); e != nil {
		t.Fatal(e)
	}
	if e := idem.Complete(ctx, request.Key, request.Hash, idempotency.Result{Code: "OK", Body: []byte(`{"task_no":"task-one"}`)}); e != nil {
		t.Fatal(e)
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	var calls int32
	producer := func(ctx context.Context, task tasks.Task) error {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return tasks.Retryable(e)
		}
		defer tx.Rollback()
		res, e := tx.ExecContext(ctx, `INSERT INTO effects VALUES('produced',1) ON DUPLICATE KEY UPDATE n=n`)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 1 {
			writer, e := outbox.Bind(tx, time.Second)
			if e != nil {
				return e
			}
			if e = writer.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test.event"}); e != nil {
				return e
			}
		}
		if e = tx.Commit(); e != nil {
			return tasks.Retryable(e)
		}
		if atomic.AddInt32(&calls, 1) == 1 {
			return tasks.Retryable(errors.New("simulate lost completion after business commit"))
		}
		return nil
	}
	final := func(ctx context.Context, task tasks.Task) error {
		_, e := db.ExecContext(ctx, `INSERT INTO effects VALUES('finished',1) ON DUPLICATE KEY UPDATE n=n`)
		return e
	}
	cfg := configuration(t)
	cfg.MySQL.Enabled = true
	if e := db.Get(&cfg.MySQL.Database, `SELECT DATABASE()`); e != nil {
		t.Fatal(e)
	}
	cfg.RabbitMQ.Enabled = true
	cfg.RabbitMQ.Exchange = client.Exchange
	cfg.RabbitMQ.Poll = 10 * time.Millisecond
	cfg.Tasks.Enabled = true
	cfg.Tasks.Poll = 10 * time.Millisecond
	cfg.Tasks.RetryInitial = 10 * time.Millisecond
	cfg.Tasks.RetryMax = 20 * time.Millisecond
	entries := []tasks.Registration{{Type: "produce", Handler: producer}, {Type: "final", Handler: final}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			done <- bootstrap.RunWorkerWithTasks(runCtx, cfg, logger.New(io.Discard, "info", "worker"), entries)
		}()
	}
	handle := func(ctx context.Context, e event.Envelope) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		store, err := inbox.Bind(tx, time.Second)
		if err != nil {
			return err
		}
		_, err = store.Process(ctx, "s0", e, func(ctx context.Context) error {
			writer, err := tasks.Bind(tx, time.Second)
			if err != nil {
				return err
			}
			follow := taskRequest()
			follow.No = "follow"
			follow.Key = "scope:follow"
			follow.Type = "final"
			_, _, err = writer.Enqueue(ctx, follow)
			return err
		})
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		ok, e := client.ConsumeOne(ctx, queue, handle)
		if e != nil {
			t.Fatal(e)
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no task event")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e := client.Publish(ctx, "test.event", envelope()); e != nil {
		t.Fatal(e)
	}
	if ok, e := client.ConsumeOne(ctx, queue, handle); e != nil || !ok {
		t.Fatal(ok, e)
	}
	store := tasks.Store{DB: db.DB, Timeout: time.Second}
	for {
		one, e := store.ReadByKey(ctx, r.Key)
		if e != nil {
			t.Fatal(e)
		}
		two, e := store.ReadByKey(ctx, "scope:follow")
		if e != nil {
			t.Fatal(e)
		}
		if one.Status == tasks.Succeeded && two.Status == tasks.Succeeded {
			if one.Attempts != 2 {
				t.Fatal(one)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("chain not complete", one, two)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("worker stop timed out")
		}
	}
	requireCount(t, db, "effects", 3)
	requireCount(t, db, "worker_tasks", 2)
	requireCount(t, db, "outbox_events", 1)
	requireCount(t, db, "inbox_events", 1)
	requireCount(t, db, "idempotent_records", 1)
}
