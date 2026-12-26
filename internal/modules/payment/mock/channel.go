// Package mock owns only the simulated provider's records.
package mock

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"time"
)

type Channel struct{ db.Store }

func (c Channel) Create(ctx context.Context, r domain.Record) (domain.Fact, error) {
	return c.run(ctx, r, "create")
}
func (c Channel) Query(ctx context.Context, r domain.Record) (domain.Fact, error) {
	return c.run(ctx, r, "query")
}
func (c Channel) Close(ctx context.Context, r domain.Record) (domain.Fact, error) {
	return c.run(ctx, r, "close")
}
func (c Channel) run(ctx context.Context, r domain.Record, op string) (f domain.Fact, err error) {
	err = c.Within(ctx, func(t *sql.Tx) error {
		now := domain.Now()
		// A close before dispatch leaves a tombstone, fencing a delayed create.
		if op != "query" {
			status := "PROCESSING"
			if op == "close" || !now.Before(r.Expires.Time) {
				status = "CLOSED"
			}
			res, e := t.ExecContext(ctx, `INSERT INTO payment_mock_channel(request_no,payment_no,order_no,amount,environment,expires_at,status,occurred_at) VALUES(?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE request_no=request_no`, r.Request, r.No, r.Order, r.Amount, c.Env, r.Expires.Time, status, now)
			if e != nil {
				return e
			}
			if n, e := res.RowsAffected(); e != nil || n > 1 {
				return errors.New("unexpected mock create result")
			}
		}
		var scenario string
		var due sql.NullTime
		var expires time.Time
		e := t.QueryRowContext(ctx, `SELECT request_no,payment_no,order_no,amount,environment,status,occurred_at,COALESCE(scenario,''),due_at,expires_at FROM payment_mock_channel WHERE request_no=? FOR UPDATE`, r.Request).Scan(&f.Request, &f.Payment, &f.Order, &f.Amount, &f.Environment, &f.Status, &f.At, &scenario, &due, &expires)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.Missing
		}
		if e != nil {
			return e
		}
		if f.Environment != c.Env || f.Payment != r.No || f.Order != r.Order || f.Amount != r.Amount || !expires.Equal(r.Expires.Time) {
			return domain.Conflict
		}
		if due.Valid {
			f.Next = due.Time
		}
		if f.Status == "PROCESSING" {
			if due.Valid && !now.Before(due.Time) {
				f.Status = "SUCCEEDED"
				f.At = due.Time
			} else if op == "close" || !now.Before(expires) {
				f.Status = "CLOSED"
				f.At = now
			}
			if f.Status != "PROCESSING" {
				if e = db.One(t.ExecContext(ctx, "UPDATE payment_mock_channel SET status=?,occurred_at=? WHERE request_no=?", f.Status, f.At, r.Request)); e != nil {
					return e
				}
			}
		}
		if f.Status == "SUCCEEDED" {
			f.Trades = []string{"T" + r.Request}
			if scenario == "DOUBLE_CHARGE" {
				f.Trades = append(f.Trades, "X"+r.Request)
			}
		}
		return nil
	})
	return
}
