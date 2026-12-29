package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"
	"time"
)

// ClaimOne claims only a registered type and consumes one attempt before execution.
// An exhausted abandoned record is terminalized, then the next poll continues.
func (s Store) ClaimOne(ctx context.Context, kind, owner string, lease time.Duration) (*Task, error) {
	if s.DB == nil || s.Timeout <= 0 || !validText(kind, 64) || !validText(owner, 128) || lease < time.Millisecond {
		return nil, errors.New("invalid task claim")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := scan(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM worker_tasks WHERE task_type=? AND task_type=BINARY ? AND ((status IN ('PENDING','RETRY_WAIT') AND next_run_at<=UTC_TIMESTAMP(3)) OR (status='RUNNING' AND locked_until<=UTC_TIMESTAMP(3))) ORDER BY next_run_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`, kind, kind))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.Attempts >= t.MaxAttempts {
		res, e := tx.ExecContext(ctx, `UPDATE worker_tasks SET status='FAILED',last_error='attempts_exhausted',locked_by=NULL,locked_until=NULL WHERE id=?`, t.ID)
		if e = affected(res, e); e != nil {
			return nil, e
		}
		return nil, tx.Commit()
	}
	if t.Version == ^uint64(0) || t.Attempts == ^uint32(0) {
		return nil, errors.New("task counter overflow")
	}
	res, err := tx.ExecContext(ctx, `UPDATE worker_tasks SET status='RUNNING',attempts=attempts+1,claim_version=claim_version+1,locked_by=?,locked_until=TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)) WHERE id=?`, owner, lease.Microseconds(), t.ID)
	if err = affected(res, err); err != nil {
		return nil, err
	}
	t, err = scan(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM worker_tasks WHERE id=?`, t.ID))
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &t, nil
}
func affected(res sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("task write: %w", mysqlplatform.RedactStatementError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}

const ownership = ` WHERE id=? AND status='RUNNING' AND locked_by=? AND claim_version=? AND locked_until>UTC_TIMESTAMP(3)`

func (s Store) Renew(ctx context.Context, t Task, lease time.Duration) error {
	if s.DB == nil || s.Timeout <= 0 || lease < time.Millisecond {
		return errors.New("invalid task renewal")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	res, err := s.DB.ExecContext(ctx, `UPDATE worker_tasks SET locked_until=GREATEST(TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)),TIMESTAMPADD(MICROSECOND,1000,locked_until))`+ownership, lease.Microseconds(), t.ID, t.Owner, t.Version)
	return affected(res, err)
}

// Finish stores only fixed error categories, never handler error text.
func (s Store) Finish(ctx context.Context, t Task, success, retry bool, delay time.Duration, category string) error {
	if s.DB == nil || s.Timeout <= 0 || delay < time.Millisecond {
		return errors.New("invalid task completion")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	state := Succeeded
	var last any
	if !success {
		state = Failed
		if retry && t.Attempts < t.MaxAttempts {
			state = RetryWait
		}
		switch category {
		case "uncertain", "timeout", "panic", "permanent", "retryable":
			last = category
		default:
			last = "unclassified"
		}
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE worker_tasks SET status=?,last_error=?,next_run_at=IF(?='RETRY_WAIT',TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)),next_run_at),locked_by=NULL,locked_until=NULL`+ownership, state, last, state, delay.Microseconds(), t.ID, t.Owner, t.Version)
	return affected(res, err)
}

// Backoff saturates before multiplication so large attempts cannot overflow.
func Backoff(attempt uint32, initial, maximum time.Duration) time.Duration {
	if initial <= 0 || maximum < initial {
		return 0
	}
	d := initial
	for attempt > 1 && d < maximum {
		if d > maximum/2 {
			return maximum
		}
		d *= 2
		attempt--
	}
	if d > maximum {
		return maximum
	}
	return d
}
