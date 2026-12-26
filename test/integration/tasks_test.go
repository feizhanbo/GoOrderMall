//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"
	"ordersys/internal/platform/tasks"
	"ordersys/test/support"
	"sync/atomic"
	"testing"
	"time"
)

func taskRequest() tasks.Request {
	return tasks.Request{No: "task-one", Key: "scope:key", Type: "fixture", BizKey: "biz-one", Payload: []byte(`{"n":18446744073709551615}`), MaxAttempts: 2, NextRunAt: time.Date(2026, 1, 1, 0, 0, 0, 123000000, time.UTC)}
}
func TestTaskStorageAndLeases(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	r := taskRequest()
	tx := txStart(t, db)
	w, _ := tasks.Bind(tx, time.Second)
	if _, fresh, e := w.Enqueue(ctx, r); e != nil || !fresh {
		t.Fatal(fresh, e)
	}
	if e := tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	requireCount(t, db, "worker_tasks", 0)
	tx = txStart(t, db)
	w, _ = tasks.Bind(tx, time.Second)
	original, fresh, e := w.Enqueue(ctx, r)
	if e != nil || !fresh {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	tx = txStart(t, db)
	w, _ = tasks.Bind(tx, time.Second)
	r.No = "new-proposal"
	r.MaxAttempts = 99
	again, fresh, e := w.Enqueue(ctx, r)
	if e != nil || fresh || again.ID != original.ID || again.MaxAttempts != 2 {
		t.Fatal(again, fresh, e)
	}
	r.Payload = []byte(`{"n":1}`)
	if _, _, e = w.Enqueue(ctx, r); !errors.Is(e, tasks.ErrConflict) {
		t.Fatal(e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	store := tasks.Store{DB: db.DB, Timeout: time.Second}
	claim, e := store.ClaimOne(ctx, "fixture", "worker-one", time.Minute)
	if e != nil || claim == nil || claim.Attempts != 1 || claim.Version != 1 {
		t.Fatal(claim, e)
	}
	if other, e := store.ClaimOne(ctx, "fixture", "worker-two", time.Minute); e != nil || other != nil {
		t.Fatal(other, e)
	}
	if e = store.Renew(ctx, *claim, time.Minute); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`UPDATE worker_tasks SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	second, e := store.ClaimOne(ctx, "fixture", "worker-two", time.Minute)
	if e != nil || second == nil || second.Attempts != 2 || second.Version != 2 {
		t.Fatal(second, e)
	}
	if e = store.Finish(ctx, *claim, true, false, time.Second, ""); !errors.Is(e, tasks.ErrLeaseLost) {
		t.Fatal("stale completion", e)
	}
	if e = store.Renew(ctx, *claim, time.Minute); !errors.Is(e, tasks.ErrLeaseLost) {
		t.Fatal("stale renewal", e)
	}
	if _, e = db.Exec(`UPDATE worker_tasks SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	if last, e := store.ClaimOne(ctx, "fixture", "worker-three", time.Minute); e != nil || last != nil {
		t.Fatal(last, e)
	}
	final, e := store.ReadByKey(ctx, r.Key)
	if e != nil || final.Status != tasks.Failed || final.Attempts != 2 || final.Owner != "" || final.LockedUntil != nil {
		t.Fatal(final, e)
	}
}

func TestTaskRunnerRetryAndDrain(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	tx := txStart(t, db)
	w, _ := tasks.Bind(tx, time.Second)
	r := taskRequest()
	r.MaxAttempts = 3
	if _, _, e := w.Enqueue(ctx, r); e != nil {
		t.Fatal(e)
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	var calls int32
	runner := tasks.Runner{Store: tasks.Store{DB: db.DB, Timeout: time.Second}, Owner: "runner", Lease: time.Second, RenewInterval: 100 * time.Millisecond, Poll: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond, ShutdownTimeout: time.Second, Registrations: []tasks.Registration{{Type: "fixture", Concurrency: 1, Timeout: 2 * time.Second, Handler: func(ctx context.Context, t tasks.Task) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return tasks.Retryable(errors.New("temporary"))
		}
		select {
		case <-time.After(300 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()
	deadline := time.Now().Add(4 * time.Second)
	for {
		got, e := runner.Store.ReadByKey(ctx, r.Key)
		if e != nil {
			t.Fatal(e)
		}
		if got.Status == tasks.Succeeded {
			if got.Attempts != 2 {
				t.Fatal(got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("runner did not finish", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not stop")
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatal(calls)
	}
}

func TestTaskFailureClassification(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	tx := txStart(t, db)
	w, _ := tasks.Bind(tx, time.Second)
	for _, kind := range []string{"permanent", "panic", "timeout", "unknown"} {
		r := taskRequest()
		r.No = kind
		r.Key = kind
		r.Type = kind
		if _, _, e := w.Enqueue(ctx, r); e != nil {
			t.Fatal(e)
		}
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	runner := tasks.Runner{Store: tasks.Store{DB: db.DB, Timeout: time.Second}, Owner: "failure", Lease: time.Second, RenewInterval: 100 * time.Millisecond, Poll: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond, ShutdownTimeout: time.Second, Registrations: []tasks.Registration{
		{Type: "permanent", Concurrency: 1, Timeout: time.Second, Handler: func(context.Context, tasks.Task) error { return tasks.Permanent(errors.New("secret")) }},
		{Type: "panic", Concurrency: 1, Timeout: time.Second, Handler: func(context.Context, tasks.Task) error { panic(nil) }},
		{Type: "timeout", Concurrency: 1, Timeout: 30 * time.Millisecond, Handler: func(ctx context.Context, _ tasks.Task) error { <-ctx.Done(); return ctx.Err() }},
	}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()
	deadline := time.Now().Add(4 * time.Second)
	for {
		var n int
		if e := db.Get(&n, `SELECT COUNT(*) FROM worker_tasks WHERE status='FAILED'`); e != nil {
			t.Fatal(e)
		}
		if n == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failure states did not settle", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"permanent", "panic", "timeout"} {
		got, e := runner.Store.ReadByKey(ctx, kind)
		want := uint32(1)
		if kind == "timeout" {
			want = 2
		}
		if e != nil || got.Attempts != want || got.LastError != kind {
			t.Fatal(got, e)
		}
	}
	unknown, e := runner.Store.ReadByKey(ctx, "unknown")
	if e != nil || unknown.Status != tasks.Pending || unknown.Attempts != 0 {
		t.Fatal(unknown, e)
	}
}

func TestTaskShutdownAndLeaseLoss(t *testing.T) {
	for _, mode := range []string{"drain", "forced", "lease_loss"} {
		t.Run(mode, func(t *testing.T) {
			db := recordsDB(t)
			ctx := context.Background()
			tx := txStart(t, db)
			w, _ := tasks.Bind(tx, time.Second)
			r := taskRequest()
			if _, _, e := w.Enqueue(ctx, r); e != nil {
				t.Fatal(e)
			}
			if e := tx.Commit(); e != nil {
				t.Fatal(e)
			}
			started := make(chan struct{})
			release := make(chan struct{})
			exited := make(chan struct{})
			handler := func(ctx context.Context, _ tasks.Task) error {
				close(started)
				defer close(exited)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			runner := tasks.Runner{Store: tasks.Store{DB: db.DB, Timeout: time.Second}, Owner: "shutdown", Lease: time.Second, RenewInterval: 40 * time.Millisecond, Poll: 10 * time.Millisecond, RetryInitial: time.Second, RetryMax: time.Second, ShutdownTimeout: 100 * time.Millisecond, Registrations: []tasks.Registration{{Type: "fixture", Concurrency: 1, Timeout: 5 * time.Second, Handler: handler}}}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runner.Run(runCtx) }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("not started")
			}
			if mode == "lease_loss" {
				if _, e := db.Exec(`UPDATE worker_tasks SET claim_version=claim_version+1,locked_by='replacement'`); e != nil {
					t.Fatal(e)
				}
				select {
				case <-exited:
				case <-time.After(time.Second):
					t.Fatal("lost lease did not cancel handler")
				}
				cancel()
			} else {
				cancel()
				if mode == "drain" {
					close(release)
				}
			}
			select {
			case e := <-done:
				if (mode == "forced") != (e != nil) {
					t.Fatal(mode, e)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown unbounded")
			}
			select {
			case <-exited:
			case <-time.After(time.Second):
				t.Fatal("handler not canceled")
			}
			got, e := runner.Store.ReadByKey(ctx, r.Key)
			if e != nil {
				t.Fatal(e)
			}
			if mode == "drain" {
				if got.Status != tasks.Succeeded {
					t.Fatal(got)
				}
			} else {
				if got.Status != tasks.Running {
					t.Fatal("unconfirmed task changed", got)
				}
				if _, e := db.Exec(`UPDATE worker_tasks SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
					t.Fatal(e)
				}
				claim, e := runner.Store.ClaimOne(ctx, "fixture", "restart", time.Minute)
				if e != nil || claim == nil || claim.Attempts != 2 {
					t.Fatal(claim, e)
				}
				if e = runner.Store.Finish(ctx, *claim, true, false, time.Second, ""); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestTaskIdentityTimingAndOutage(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	store := tasks.Store{DB: db.DB, Timeout: time.Second}
	for i, key := range []string{"A", "a", "é", "e", "key", "key "} {
		tx := txStart(t, db)
		w, _ := tasks.Bind(tx, time.Second)
		r := taskRequest()
		r.No = fmt.Sprint(i)
		r.Key = key
		if _, fresh, e := w.Enqueue(ctx, r); e != nil || !fresh {
			t.Fatal(key, fresh, e)
		}
		if e := tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	requireCount(t, db, "worker_tasks", 6)
	tx := txStart(t, db)
	w, _ := tasks.Bind(tx, time.Second)
	r := taskRequest()
	r.No = "0"
	r.Key = "different"
	if _, _, e := w.Enqueue(ctx, r); !errors.Is(e, tasks.ErrConflict) {
		t.Fatal("number conflict", e)
	}
	if e := tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`UPDATE worker_tasks SET next_run_at=TIMESTAMPADD(HOUR,1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	if claim, e := store.ClaimOne(ctx, "fixture", "test", time.Second); e != nil || claim != nil {
		t.Fatal("claimed future", claim, e)
	}
	if _, e := db.Exec(`UPDATE worker_tasks SET next_run_at=UTC_TIMESTAMP(3),claim_version=18446744073709551615 WHERE task_no='0'`); e != nil {
		t.Fatal(e)
	}
	if _, e := store.ClaimOne(ctx, "fixture", "test", time.Second); e == nil {
		t.Fatal("version overflow accepted")
	}
	got, e := store.ReadByNo(ctx, "0")
	if e != nil || got.Attempts != 0 || got.Status != tasks.Pending {
		t.Fatal(got, e)
	}
	cfg := configuration(t).MySQL
	if e = db.Get(&cfg.Database, `SELECT DATABASE()`); e != nil {
		t.Fatal(e)
	}
	proxy, e := support.NewProxy(cfg.Addr)
	if e != nil {
		t.Fatal(e)
	}
	defer proxy.Close()
	cfg.Addr = proxy.Addr()
	connection, e := mysqlplatform.Open(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer connection.Close()
	interrupted := tasks.Store{DB: connection.DB, Timeout: 100 * time.Millisecond}
	proxy.Block(true)
	if _, e = interrupted.ReadByNo(ctx, "0"); e == nil {
		t.Fatal("outage hidden")
	}
	proxy.Block(false)
	if _, e = interrupted.ReadByNo(ctx, "0"); e != nil {
		t.Fatal("recovery failed", e)
	}
}
func TestTaskRenewalAndTypeConcurrency(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	tx := txStart(t, db)
	w, _ := tasks.Bind(tx, time.Second)
	for i := 0; i < 3; i++ {
		r := taskRequest()
		r.No = fmt.Sprint(i)
		r.Key = r.No
		if _, _, e := w.Enqueue(ctx, r); e != nil {
			t.Fatal(e)
		}
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	var active, maximum int32
	started := make(chan struct{}, 3)
	runner := tasks.Runner{Store: tasks.Store{DB: db.DB, Timeout: time.Second}, Owner: "renewal", Lease: 300 * time.Millisecond, RenewInterval: 60 * time.Millisecond, Poll: 10 * time.Millisecond, RetryInitial: time.Second, RetryMax: time.Second, ShutdownTimeout: time.Second, Registrations: []tasks.Registration{{Type: "fixture", Concurrency: 1, Timeout: 3 * time.Second, Handler: func(ctx context.Context, _ tasks.Task) error {
		n := atomic.AddInt32(&active, 1)
		defer atomic.AddInt32(&active, -1)
		if n > atomic.LoadInt32(&maximum) {
			atomic.StoreInt32(&maximum, n)
		}
		started <- struct{}{}
		select {
		case <-time.After(650 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("not started")
	}
	time.Sleep(420 * time.Millisecond)
	var expired int
	if e := db.Get(&expired, `SELECT COUNT(*) FROM worker_tasks WHERE status='RUNNING' AND locked_until<=UTC_TIMESTAMP(3)`); e != nil || expired != 0 {
		t.Fatal("renewal did not extend lease", expired, e)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		var n int
		if e := db.Get(&n, `SELECT COUNT(*) FROM worker_tasks WHERE status='SUCCEEDED'`); e != nil {
			t.Fatal(e)
		}
		if n == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tasks not finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if atomic.LoadInt32(&maximum) != 1 {
		t.Fatal("type concurrency exceeded", maximum)
	}
}
