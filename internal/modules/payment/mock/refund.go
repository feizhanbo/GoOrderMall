package mock

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/shared/contract"
	"time"
)

func (c Channel) Dispatch(ctx context.Context, request, no string, amount uint64) (domain.RefundOutcome, error) {
	r, e := c.DB.ExecContext(ctx, `INSERT INTO payment_mock_refund(request_no,refund_no,amount,environment,status,occurred_at) VALUES(?,?,?,?,'PROCESSING',UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE request_no=request_no`, request, no, amount, c.Env)
	if e != nil {
		return domain.RefundOutcome{}, e
	}
	if _, e = r.RowsAffected(); e != nil {
		return domain.RefundOutcome{}, e
	}
	return c.Lookup(ctx, request)
}
func (c Channel) Lookup(ctx context.Context, request string) (domain.RefundOutcome, error) {
	var x domain.RefundOutcome
	var due sql.NullTime
	e := c.DB.QueryRowContext(ctx, `SELECT request_no,refund_no,amount,status,occurred_at,due_at,retryable,resolved FROM payment_mock_refund WHERE request_no=? AND environment=?`, request, c.Env).Scan(&x.Request, &x.No, &x.Amount, &x.Status, &x.At, &due, &x.Retryable, &x.Resolved)
	if errors.Is(e, sql.ErrNoRows) {
		return x, domain.Missing
	}
	if due.Valid && !domain.Now().Before(due.Time) {
		x.Status = "SUCCEEDED"
		x.At = due.Time
	}
	return x, e
}
func (c Channel) TriggerRefund(ctx context.Context, a audit.RefundActor, no string, x Scenario) (db.RefundOperation, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	var out db.RefundOperation
	var fresh bool
	status := "SUCCEEDED"
	switch x.Kind {
	case "UNKNOWN":
		status = "UNKNOWN"
	case "FAILURE":
		status = "FAILED"
	case "SUCCESS", "DROP", "DELAY", "DUPLICATE", "OUT_OF_ORDER":
	default:
		return out, false, domain.Invalid
	}
	if (x.Kind == "DELAY") != (x.Delay != 0) {
		return out, false, domain.Invalid
	}
	e := c.Within(ctx, func(t *sql.Tx) error {
		var n domain.Notice
		n.Refund = no
		n.Merchant = domain.Merchant
		n.App = domain.App
		n.Env = c.Env
		n.Currency = "CNY"
		e := t.QueryRowContext(ctx, `SELECT r.active_request,r.order_no,p.payment_no,p.channel_trade_no,r.refund_amount FROM payment_refund r JOIN payment_trade p ON r.source_trade_id=p.id WHERE r.refund_no=? AND BINARY r.refund_no=? AND p.environment=? AND r.active_request IS NOT NULL FOR UPDATE`, no, no, c.Env).Scan(&n.ChannelRefund, &n.Order, &n.Payment, &n.Trade, &n.Amount)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.Missing
		}
		if e != nil {
			return e
		}
		out, fresh, e = c.Operation(ctx, t, a, no, "mock.trigger", db.RefundCommand{Reason: x.Reason, Scenario: x.Kind, Delay: x.Delay})
		if e != nil || !fresh {
			return e
		}
		now := domain.Now()
		var due any
		n.At = contract.Timestamp{Time: now.Add(time.Duration(x.Delay) * time.Millisecond)}
		n.Status = status
		n.Event = "refund-" + out.No
		if x.Delay > 0 {
			due = n.At.Time
			status = "PROCESSING"
		}
		r, e := t.ExecContext(ctx, `UPDATE payment_mock_refund SET status=?,occurred_at=?,due_at=? WHERE request_no=? AND environment=? AND status IN ('UNKNOWN','PROCESSING') AND due_at IS NULL`, status, now, due, n.ChannelRefund, c.Env)
		if e != nil {
			return e
		}
		if count, e := r.RowsAffected(); e != nil || count != 1 {
			return domain.Conflict
		}
		if x.Kind == "DROP" || x.Kind == "UNKNOWN" {
			return nil
		}
		for i := 0; i < 2; i++ {
			if i == 1 {
				switch x.Kind {
				case "DUPLICATE":
				case "OUT_OF_ORDER":
					n.Event += "-prior"
					n.Status = "PROCESSING"
					n.At.Time = now.Add(-time.Millisecond)
				default:
					return nil
				}
			}
			b, e := json.Marshal(n)
			if e != nil {
				return e
			}
			if e = db.One(t.ExecContext(ctx, "INSERT INTO payment_refund_delivery(operation_no,position_no,notice,next_at) VALUES(?,?,?,?)", out.No, i, b, now.Add(time.Duration(x.Delay)*time.Millisecond))); e != nil {
				return e
			}
		}
		return nil
	})
	return out, fresh, e
}

func (d Delivery) RefundOnce(ctx context.Context) (bool, error) {
	ctx, c := context.WithTimeout(ctx, d.Timeout*3)
	defer c()
	token, e := domain.Number()
	if e != nil {
		return false, e
	}
	var no string
	var pos, attempt int
	var raw []byte
	e = d.Within(ctx, func(t *sql.Tx) error {
		e := t.QueryRowContext(ctx, `SELECT operation_no,position_no,attempts,notice FROM payment_refund_delivery WHERE status='PENDING' AND next_at<=UTC_TIMESTAMP(3) ORDER BY next_at,position_no LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&no, &pos, &attempt, &raw)
		if e != nil {
			return e
		}
		if attempt >= 6 {
			return db.One(t.ExecContext(ctx, "UPDATE payment_refund_delivery SET status='FAILED' WHERE operation_no=? AND position_no=?", no, pos))
		}
		return db.One(t.ExecContext(ctx, "UPDATE payment_refund_delivery SET attempts=attempts+1,next_at=?,lease_token=? WHERE operation_no=? AND position_no=?", domain.Now().Add(d.Timeout*4), token, no, pos))
	})
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil || attempt >= 6 {
		return e == nil, e
	}
	ok, retry := d.post(ctx, domain.RefundPath, raw)
	state := "FAILED"
	at := domain.Now()
	if ok {
		state = "DELIVERED"
	} else if retry && attempt < 5 {
		state = "PENDING"
		at = at.Add(time.Duration([]int{5, 15, 30, 60, 120}[attempt]) * time.Second)
	}
	return true, db.One(d.DB.ExecContext(ctx, "UPDATE payment_refund_delivery SET status=?,next_at=?,lease_token=NULL WHERE operation_no=? AND position_no=? AND lease_token=?", state, at, no, pos, token))
}
