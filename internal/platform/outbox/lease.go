package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"
	"strings"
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
	Manual  bool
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
	tx, err := l.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,event_id,claim_version,retry_count,COALESCE(last_error='manual_retry',0),status='PUBLISHING' FROM outbox_events WHERE (status IN ('NEW','RETRY_WAIT') AND (next_retry_at IS NULL OR next_retry_at<=UTC_TIMESTAMP(3))) OR (status='PUBLISHING' AND locked_until<=UTC_TIMESTAMP(3)) ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED`, batch)
	if err != nil {
		return nil, mysqlplatform.RedactStatementError(err)
	}
	claims := []Claim{}
	var abandoned []uint64
	for rows.Next() {
		var c Claim
		var expired bool
		if err = rows.Scan(&c.ID, &c.EventID, &c.Version, &c.Retries, &c.Manual, &expired); err != nil {
			rows.Close()
			return nil, err
		}
		if expired && c.Manual {
			abandoned = append(abandoned, c.ID)
			continue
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
	// Only touch rows selected by SKIP LOCKED. Expiry cannot grant a second manual publish.
	for _, id := range abandoned {
		res, e := tx.ExecContext(ctx, "UPDATE outbox_events SET status='DEAD',last_error='attempts_exhausted',locked_by=NULL,locked_until=NULL WHERE id=? AND status='PUBLISHING'", id)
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
	// All ids are exclusively locked by this transaction. Increment the
	// individual fencing tokens in one statement without serial round trips.
	if len(claims) > 0 {
		args := []any{owner, lease.Microseconds()}
		for _, c := range claims {
			args = append(args, c.ID)
		}
		marks := strings.Repeat(",?", len(claims)-1)
		res, e := tx.ExecContext(ctx, `UPDATE outbox_events SET status='PUBLISHING',locked_by=?,locked_until=TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)),claim_version=claim_version+1 WHERE id IN (?`+marks+")", args...)
		if e != nil {
			return nil, mysqlplatform.RedactStatementError(e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return nil, e
		}
		if n != int64(len(claims)) {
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
		if permanent || c.Manual || retries >= maxAttempts {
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

// A stale token can never complete another owner's attempt, even when
// valid siblings are updated in the same statement.
func (l Leases) finishPublished(ctx context.Context, claims []Claim) error {
	if len(claims) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	args := []any{claims[0].Owner}
	for _, c := range claims {
		if c.Owner != claims[0].Owner || c.Manual {
			return ErrLeaseLost
		}
		args = append(args, c.ID, c.Version)
	}
	res, e := l.DB.ExecContext(ctx, `UPDATE outbox_events SET status='PUBLISHED',next_retry_at=NULL,published_at=UTC_TIMESTAMP(3),last_error=NULL,locked_by=NULL,locked_until=NULL WHERE status='PUBLISHING' AND locked_by=? AND locked_until>UTC_TIMESTAMP(3) AND (id,claim_version) IN ((?,?)`+strings.Repeat(",(?,?)", len(claims)-1)+")", args...)
	if e != nil {
		return mysqlplatform.RedactStatementError(e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n != int64(len(claims)) {
		return ErrLeaseLost
	}
	return nil
}
