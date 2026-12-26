package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"
	"time"
	"unicode/utf8"
)

var ErrLeaseLost = errors.New("outbox lease ownership lost")

type Claim struct {
	ID      uint64
	EventID string
	Owner   string
	Version uint64
	Retries uint32
}
type Leases struct {
	DB      *sql.DB
	Timeout time.Duration
}

func (l Leases) Claim(ctx context.Context, owner string, lease time.Duration, batch int) ([]Claim, error) {
	if l.DB == nil || l.Timeout <= 0 || lease < time.Millisecond || batch < 1 || batch > 1000 || !utf8.ValidString(owner) || utf8.RuneCountInString(owner) < 1 || utf8.RuneCountInString(owner) > 128 {
		return nil, errors.New("invalid outbox claim configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	tx, err := l.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,event_id,claim_version,retry_count FROM outbox_events WHERE (status IN ('NEW','RETRY_WAIT') AND (next_retry_at IS NULL OR next_retry_at<=UTC_TIMESTAMP(3))) OR (status='PUBLISHING' AND locked_until<=UTC_TIMESTAMP(3)) ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED`, batch)
	if err != nil {
		return nil, mysqlplatform.RedactStatementError(err)
	}
	claims := []Claim{}
	for rows.Next() {
		var c Claim
		if err = rows.Scan(&c.ID, &c.EventID, &c.Version, &c.Retries); err != nil {
			rows.Close()
			return nil, err
		}
		if c.Version == ^uint64(0) {
			rows.Close()
			return nil, errors.New("outbox claim version overflow")
		}
		c.Version++
		c.Owner = owner
		claims = append(claims, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, c := range claims {
		res, e := tx.ExecContext(ctx, `UPDATE outbox_events SET status='PUBLISHING',locked_by=?,locked_until=TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)),claim_version=? WHERE id=?`, owner, lease.Microseconds(), c.Version, c.ID)
		if e != nil {
			return nil, mysqlplatform.RedactStatementError(e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return nil, e
		}
		if n != 1 {
			return nil, ErrLeaseLost
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return claims, nil
}

// Finish only accepts stable error categories, never raw broker messages or payload.
func (l Leases) Finish(ctx context.Context, c Claim, success, permanent bool, delay time.Duration, maxAttempts uint32, category string) error {
	if l.DB == nil || l.Timeout <= 0 || maxAttempts == 0 || delay < time.Millisecond {
		return errors.New("invalid outbox finish configuration")
	}
	status := "PUBLISHED"
	var next any
	var message any
	retries := c.Retries
	if !success {
		if retries == ^uint32(0) {
			return errors.New("outbox retry overflow")
		}
		retries++
		status = "RETRY_WAIT"
		if permanent || retries >= maxAttempts {
			status = "DEAD"
		} else {
			next = delay.Microseconds()
		}
		switch category {
		case "invalid_event", "publish_failed":
			message = category
		default:
			message = "publish_failed"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	res, err := l.DB.ExecContext(ctx, `UPDATE outbox_events SET status=?,retry_count=?,next_retry_at=IF(? IS NULL,NULL,TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3))),published_at=IF(?='PUBLISHED',UTC_TIMESTAMP(3),NULL),last_error=?,locked_by=NULL,locked_until=NULL WHERE id=? AND status='PUBLISHING' AND locked_by=? AND claim_version=? AND locked_until>UTC_TIMESTAMP(3)`, status, retries, next, next, status, message, c.ID, c.Owner, c.Version)
	if err != nil {
		return fmt.Errorf("finish outbox: %w", mysqlplatform.RedactStatementError(err))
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
