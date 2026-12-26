package tasks

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Runner struct {
	Store                                                               Store
	Owner                                                               string
	Lease, RenewInterval, Poll, RetryInitial, RetryMax, ShutdownTimeout time.Duration
	Registrations                                                       []Registration
	Log                                                                 func(Task, string)
}

func (r Runner) Validate() error {
	if r.Store.DB == nil || r.Store.Timeout <= 0 || !validText(r.Owner, 128) || r.Lease < time.Millisecond || r.RenewInterval <= 0 || r.RenewInterval >= r.Lease || r.Poll <= 0 || r.RetryInitial < time.Millisecond || r.RetryMax < r.RetryInitial || r.ShutdownTimeout <= 0 {
		return errors.New("invalid task runner configuration")
	}
	return validateRegistrations(r.Registrations)
}
func (r Runner) log(t Task, code string) {
	if r.Log != nil {
		r.Log(t, code)
	}
}
func (r Runner) Run(ctx context.Context) error {
	if err := r.Validate(); err != nil {
		return err
	}
	entries := append([]Registration(nil), r.Registrations...)
	work, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for _, entry := range entries {
		for i := 0; i < entry.Concurrency; i++ {
			wg.Add(1)
			go func(e Registration) { defer wg.Done(); r.slot(ctx, work, e) }(entry)
		}
	}
	wg.Add(1)
	go func() { defer wg.Done(); r.diagnose(ctx, entries) }()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	<-ctx.Done()
	timer := time.NewTimer(r.ShutdownTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		cancel()
		<-done
		return errors.New("task shutdown deadline reached; unfinished leases retained")
	}
}
func (r Runner) slot(pull, work context.Context, e Registration) {
	for pull.Err() == nil {
		t, err := r.Store.ClaimOne(pull, e.Type, r.Owner, r.Lease)
		if err != nil {
			if pull.Err() == nil {
				r.log(Task{Type: e.Type}, "claim_failed")
			}
		} else if t != nil {
			if pull.Err() != nil {
				return
			}
			r.execute(work, e, *t)
			continue
		}
		timer := time.NewTimer(r.Poll)
		select {
		case <-pull.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (r Runner) execute(work context.Context, e Registration, t Task) {
	ctx, cancel := context.WithTimeout(work, e.Timeout)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- invoke(ctx, e.Handler, t) }()
	tick := time.NewTicker(r.RenewInterval)
	defer tick.Stop()
	r.log(t, "started")
	var executionErr error
	owned := true
	expired := ctx.Done()
	for {
		select {
		case <-work.Done():
			return
		case <-expired:
			cancel()
			expired = nil
			tick.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				executionErr = context.DeadlineExceeded
			}
			r.log(t, "execution_canceled")
		// Keep the execution slot until the handler exits; never spawn unbounded timed-out handlers.
		case <-tick.C:
			if err := r.Store.Renew(ctx, t, r.Lease); err != nil {
				owned = false
				cancel()
				tick.Stop()
				r.log(t, "lease_lost")
			}
		case err := <-result:
			if !owned || work.Err() != nil {
				return
			}
			if executionErr != nil {
				err = executionErr
			} else if ctx.Err() != nil {
				err = ctx.Err()
			}
			retry, category := classify(err)
			delay := Backoff(t.Attempts, r.RetryInitial, r.RetryMax)
			if finishErr := r.Store.Finish(work, t, err == nil, retry, delay, category); finishErr != nil {
				r.log(t, "completion_not_recorded")
			} else {
				code := "succeeded"
				if err != nil {
					code = "failed"
					if retry && t.Attempts < t.MaxAttempts {
						code = "retry_wait"
					}
				}
				r.log(t, code)
			}
			return
		}
	}
}
func (r Runner) diagnose(ctx context.Context, entries []Registration) {
	known := map[string]bool{}
	for _, e := range entries {
		known[e.Type] = true
	}
	reported := map[string]bool{}
	for ctx.Err() == nil {
		query, cancel := context.WithTimeout(ctx, r.Store.Timeout)
		rows, err := r.Store.DB.QueryContext(query, `SELECT DISTINCT task_type FROM worker_tasks WHERE status IN ('PENDING','RETRY_WAIT','RUNNING')`)
		if err == nil {
			for rows.Next() {
				var kind string
				if err = rows.Scan(&kind); err != nil {
					break
				}
				if !known[kind] && !reported[kind] {
					r.log(Task{Type: kind}, "unregistered_type")
					reported[kind] = true
				}
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			r.log(Task{}, "diagnostic_failed")
		}
		timer := time.NewTimer(r.Poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
