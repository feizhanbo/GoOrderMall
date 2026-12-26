package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

func (s Store) Emit(ctx context.Context, t *sql.Tx, kind, route, aggregate, no, trace string, body any) error {
	id, e := domain.Number()
	if e != nil {
		return e
	}
	raw, e := json.Marshal(body)
	if e != nil {
		return e
	}
	env := event.Envelope{EventID: id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-8" + id[17:20] + "-" + id[20:], EventType: kind, EventVersion: 1, OccurredAt: contract.Timestamp{Time: domain.Now()}, Producer: "payment", AggregateType: aggregate, AggregateID: contract.ID(no), TraceID: trace, Payload: raw}
	if kind == "AdminOperationRecorded" {
		if _, e = audit.Decode(env); e != nil {
			return e
		}
	}
	w, e := outbox.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	return w.Append(ctx, outbox.Record{Envelope: env, RoutingKey: route})
}
func (s Store) trades(ctx context.Context, t *sql.Tx, r domain.Record, f domain.Fact) error {
	for i, no := range f.Trades {
		if no == "" {
			return domain.Invalid
		}
		res, e := t.ExecContext(ctx, "INSERT INTO payment_trade(channel_code,merchant_no,environment,channel_trade_no,payment_no,order_no,amount,currency_code,paid_at) VALUES('MOCK','ordersys-mock',?,?,?, ?,?,'CNY',?)", s.Env, no, r.No, r.Order, r.Amount, f.At)
		if e = One(res, e); e != nil {
			return e
		}
		id, e := res.LastInsertId()
		if e != nil {
			return e
		}
		if i == 0 && f.At.Before(r.Expires.Time) && r.Status != "CLOSED" && r.Status != "FAILED" && r.Status != "SUCCEEDED" {
			if e = One(t.ExecContext(ctx, "UPDATE payment_gate SET winner_trade_id=? WHERE order_no=? AND winner_trade_id IS NULL", id, r.Order)); e != nil {
				return e
			}
		}
		if e = s.Emit(ctx, t, "PaymentSucceeded", "payment.succeeded.v1", "Payment", r.No, "", map[string]any{"order_no": r.Order, "payment_no": r.No, "channel_trade_no": no, "amount": r.Amount, "currency": "CNY", "paid_at": contract.Timestamp{Time: f.At}}); e != nil {
			return e
		}
	}
	return nil
}

// Apply only accepts the active attempt and the current query lease.
func (s Store) Apply(ctx context.Context, r domain.Record, f domain.Fact) (out domain.Record, alert bool, err error) {
	err = s.Within(ctx, func(t *sql.Tx) error {
		g, e := lock(ctx, t, r.Order)
		if e != nil {
			return e
		}
		out, e = scan(t.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=? FOR UPDATE", r.No))
		if e != nil {
			return e
		}
		if domain.Terminal(out.Status) || out.Token != r.Token || out.Status != r.Status {
			return nil
		}
		if g.active != r.No {
			return domain.Conflict
		}
		now := domain.Now()
		if f.Request != r.Request || f.Payment != r.No || f.Order != r.Order || f.Environment != s.Env || f.Amount != r.Amount {
			f.Status = "UNKNOWN"
		}
		var next, paid, closed, trade any
		var amount uint64
		switch f.Status {
		case "SUCCEEDED":
			if len(f.Trades) == 0 || f.At.IsZero() {
				return domain.Invalid
			}
			if e = s.trades(ctx, t, r, f); e != nil {
				return e
			}
			paid = f.At
			trade = f.Trades[0]
			amount = r.Amount
		case "FAILED", "CLOSED":
			if f.Status == "CLOSED" {
				closed = now
			}
			if e = One(t.ExecContext(ctx, "UPDATE payment_gate SET active_payment_no=NULL WHERE order_no=? AND active_payment_no=?", r.Order, r.No)); e != nil {
				return e
			}
		case "PROCESSING":
			at := now.Add(30 * time.Second)
			if !f.Next.IsZero() && f.Next.Before(at) {
				at = f.Next
			}
			if r.Expires.Before(at) {
				at = r.Expires.Time
			}
			next = at
			if g.closing {
				next = now.Add(5 * time.Second)
			}
		default:
			f.Status = "UNKNOWN"
			var start, manual sql.NullTime
			if e = t.QueryRowContext(ctx, "SELECT unknown_since,manual_at FROM payment_order WHERE id=?", r.ID).Scan(&start, &manual); e != nil {
				return e
			}
			if !start.Valid {
				next = now
			} else {
				next = domain.Next(start.Time, now)
				alert = !manual.Valid && !now.Before(start.Time.Add(30*time.Minute))
			}
		}
		if e = One(t.ExecContext(ctx, `UPDATE payment_order SET status=?,paid_amount=?,paid_at=?,closed_at=?,channel_trade_no=?,
 unknown_since=IF(?='UNKNOWN',COALESCE(unknown_since,?),unknown_since),manual_at=IF(?,?,manual_at),
 next_check_at=?,check_token=NULL,check_until=NULL WHERE id=?`, f.Status, amount, paid, closed, trade, f.Status, now, alert, now, next, r.ID)); e != nil {
			return e
		}
		if out.Status != f.Status {
			if e = One(t.ExecContext(ctx, "UPDATE payment_attempt SET status=? WHERE payment_id=? AND status=?", f.Status, r.ID, out.Status)); e != nil {
				return e
			}
		}
		out.Status = f.Status
		out.Token = ""
		return nil
	})
	return
}
func (s Store) Claim(ctx context.Context, no string, due bool) (domain.Record, bool, error) {
	var r domain.Record
	token, e := domain.Number()
	if e != nil {
		return r, false, e
	}
	now := domain.Now()
	res, e := s.DB.ExecContext(ctx, `UPDATE payment_order SET check_token=?,check_until=? WHERE payment_no=? AND (?=0 OR next_check_at<=UTC_TIMESTAMP(3)) AND status IN ('INIT','UNKNOWN','PROCESSING') AND (check_until IS NULL OR check_until<=?)`, token, now.Add(s.Timeout), no, due, now)
	if e != nil {
		return r, false, e
	}
	n, e := res.RowsAffected()
	if e != nil || n == 0 {
		return r, false, e
	}
	r, e = scan(s.DB.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=? AND p.check_token=?", no, token))
	return r, e == nil, e
}
func (s Store) Due(ctx context.Context) (string, error) {
	var no string
	e := s.DB.QueryRowContext(ctx, "SELECT payment_no FROM payment_order WHERE next_check_at<=UTC_TIMESTAMP(3) AND (check_until IS NULL OR check_until<=UTC_TIMESTAMP(3)) ORDER BY next_check_at,id LIMIT 1").Scan(&no)
	if errors.Is(e, sql.ErrNoRows) {
		return "", nil
	}
	return no, e
}
