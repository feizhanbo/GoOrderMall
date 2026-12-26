// Package outbox persists events in the caller's local transaction.
package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"
	"time"
	"unicode/utf8"

	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
)

// Writer cannot commit, roll back, or execute caller-supplied SQL.
type Writer struct {
	tx      *sql.Tx
	timeout time.Duration
}

// Bind is an infrastructure-only entry point. The caller owns tx's lifetime.
func Bind(tx *sql.Tx, timeout time.Duration) (*Writer, error) {
	if tx == nil || timeout <= 0 {
		return nil, errors.New("outbox requires transaction and positive timeout")
	}
	return &Writer{tx, timeout}, nil
}

var ErrInvalidEvent = errors.New("invalid stored outbox event")

type Record struct {
	Envelope         event.Envelope
	RoutingKey       string
	AggregateVersion *uint64
}

func (w *Writer) Append(ctx context.Context, r Record) error {
	if err := r.Envelope.Validate(); err != nil {
		return fmt.Errorf("outbox envelope: %w", err)
	}
	if !utf8.ValidString(r.RoutingKey) || utf8.RuneCountInString(r.RoutingKey) == 0 || utf8.RuneCountInString(r.RoutingKey) > 128 {
		return errors.New("invalid outbox routing key")
	}
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	e := r.Envelope
	result, err := w.tx.ExecContext(ctx, `INSERT INTO outbox_events
 (event_id,event_type,producer,occurred_at,event_version,aggregate_type,aggregate_id,aggregate_version,routing_key,trace_id,payload)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`, e.EventID, e.EventType, e.Producer, e.OccurredAt.UTC().Truncate(time.Millisecond), e.EventVersion, e.AggregateType, string(e.AggregateID), r.AggregateVersion, r.RoutingKey, e.TraceID, []byte(e.Payload))
	if err != nil {
		return fmt.Errorf("append outbox: %w", mysqlplatform.RedactStatementError(err))
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("outbox affected rows: %w", err)
	}
	if rows != 1 {
		return errors.New("outbox insert did not affect one row")
	}
	return nil
}

// Read reconstructs an immutable envelope after commit. It performs no delivery.
func Read(ctx context.Context, db *sql.DB, timeout time.Duration, eventID string) (Record, error) {
	var r Record
	if db == nil || timeout <= 0 {
		return r, errors.New("outbox requires database and positive timeout")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var at time.Time
	var trace sql.NullString
	var payload []byte
	var aggregateID string
	err := db.QueryRowContext(ctx, `SELECT event_id,event_type,producer,occurred_at,event_version,aggregate_type,aggregate_id,aggregate_version,routing_key,trace_id,payload FROM outbox_events WHERE event_id=?`, eventID).Scan(
		&r.Envelope.EventID, &r.Envelope.EventType, &r.Envelope.Producer, &at, &r.Envelope.EventVersion, &r.Envelope.AggregateType, &aggregateID, &r.AggregateVersion, &r.RoutingKey, &trace, &payload)
	if err != nil {
		return r, fmt.Errorf("read outbox: %w", mysqlplatform.RedactStatementError(err))
	}
	r.Envelope.OccurredAt = contract.Timestamp{Time: at.UTC()}
	r.Envelope.AggregateID = contract.ID(aggregateID)
	r.Envelope.TraceID = trace.String
	r.Envelope.Payload = json.RawMessage(payload)
	if err = r.Envelope.Validate(); err != nil {
		return r, fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	return r, nil
}
