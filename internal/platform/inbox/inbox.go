// Package inbox records consumer effects in the consumer's local transaction.
package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"

	"ordersys/internal/shared/event"
	"time"
	"unicode/utf8"
)

var ErrState = errors.New("inbox record is not safely processed")

type Store struct {
	tx      *sql.Tx
	timeout time.Duration
}

func Bind(tx *sql.Tx, timeout time.Duration) (*Store, error) {
	if tx == nil || timeout <= 0 {
		return nil, errors.New("inbox requires transaction and positive timeout")
	}
	return &Store{tx, timeout}, nil
}

// Process must be called inside a caller-owned transaction, committed only on nil.
// effect may only perform local transactional work. No network calls or ACK here.
func (s *Store) Process(ctx context.Context, consumer string, e event.Envelope, effect func(context.Context) error) (bool, error) {
	if !utf8.ValidString(consumer) || utf8.RuneCountInString(consumer) < 1 || utf8.RuneCountInString(consumer) > 128 || effect == nil {
		return false, errors.New("invalid inbox consumer/effect")
	}
	if err := e.Validate(); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	inserted, err := s.tx.ExecContext(ctx, `INSERT INTO inbox_events(consumer_name,event_id,event_type) VALUES(?,?,?) ON DUPLICATE KEY UPDATE id=id`, consumer, e.EventID, e.EventType)
	if err != nil {
		return false, fmt.Errorf("insert inbox: %w", mysqlplatform.RedactStatementError(err))
	}
	rows, err := inserted.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows != 0 && rows != 1 {
		return false, ErrState
	}
	if rows == 0 {
		var status, eventType string
		if err = s.tx.QueryRowContext(ctx, `SELECT status,event_type FROM inbox_events WHERE consumer_name=? AND event_id=? FOR UPDATE`, consumer, e.EventID).Scan(&status, &eventType); err != nil {
			return false, fmt.Errorf("read inbox: %w", mysqlplatform.RedactStatementError(err))
		}
		if status != "PROCESSED" || eventType != e.EventType {
			return false, ErrState
		}
		return false, nil
	}
	if err = effect(ctx); err != nil {
		return false, fmt.Errorf("inbox effect: %w", err)
	}
	res, err := s.tx.ExecContext(ctx, `UPDATE inbox_events SET status='PROCESSED',processed_at=UTC_TIMESTAMP(3) WHERE consumer_name=? AND event_id=? AND status='PROCESSING'`, consumer, e.EventID)
	if err != nil {
		return false, fmt.Errorf("complete inbox: %w", mysqlplatform.RedactStatementError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, ErrState
	}
	return true, nil
}
