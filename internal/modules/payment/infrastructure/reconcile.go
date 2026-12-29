package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/payment/domain"
	"time"
)

type CheckBatch struct{ Kind, Token, After string }

func (s Store) BeginChecks(ctx context.Context, kind string) (CheckBatch, error) {
	token, e := domain.Number()
	if e != nil {
		return CheckBatch{}, e
	}
	b := CheckBatch{Kind: kind, Token: token}
	e = s.Within(ctx, func(t *sql.Tx) error {
		res, e := t.ExecContext(ctx, "INSERT INTO payment_reconcile_cursor(environment,kind,last_request,next_at) VALUES(?,?,'',UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE kind=kind", s.Env, kind)
		if e != nil {
			return e
		}
		if _, e = res.RowsAffected(); e != nil {
			return e
		}
		e = t.QueryRowContext(ctx, "SELECT last_request FROM payment_reconcile_cursor WHERE environment=? AND kind=? AND next_at<=UTC_TIMESTAMP(3) FOR UPDATE", s.Env, kind).Scan(&b.After)
		if e != nil {
			return e
		}
		return One(t.ExecContext(ctx, "UPDATE payment_reconcile_cursor SET token=?,next_at=TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)) WHERE environment=? AND kind=?", token, s.Timeout.Microseconds(), s.Env, kind))
	})
	return b, e
}

func (s Store) LocalBills(ctx context.Context, b CheckBatch, size int) ([]domain.LocalBill, error) {
	query := "SELECT channel_request_no,status,payment_id,'' FROM payment_attempt"
	if b.Kind == domain.RefundBill {
		query = "SELECT channel_request_no,status,0,refund_no FROM refund_attempt"
	}
	rows, e := s.DB.QueryContext(ctx, query+" WHERE channel_code='MOCK' AND BINARY channel_request_no>? ORDER BY BINARY channel_request_no LIMIT ?", b.After, size)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []domain.LocalBill
	var ids []uint64
	for rows.Next() {
		var v domain.LocalBill
		var id uint64
		if e = rows.Scan(&v.Request, &v.Status, &id, &v.No); e != nil {
			return nil, e
		}
		out = append(out, v)
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	for i := range out {
		v := &out[i]
		if b.Kind == domain.PaymentBill {
			e = s.DB.QueryRowContext(ctx, "SELECT payment_no,order_no,amount,currency_code,paid_amount,status,manual_at IS NOT NULL FROM payment_order WHERE id=?", ids[i]).Scan(&v.No, &v.Order, &v.Amount, &v.Currency, &v.Paid, &v.Status, &v.Manual)
		} else {
			var state string
			var trade uint64
			e = s.DB.QueryRowContext(ctx, "SELECT order_no,refund_amount,currency_code,COALESCE(active_request,''),status,manual_at IS NOT NULL,refund_kind,source_trade_id FROM payment_refund WHERE refund_no=?", v.No).Scan(&v.Order, &v.Amount, &v.Currency, &v.Active, &state, &v.Manual, &v.Kind, &trade)
			if e == nil {
				e = s.DB.QueryRowContext(ctx, "SELECT payment_no FROM payment_trade WHERE id=? AND environment=? AND order_no=? AND currency_code=? AND amount>=?", trade, s.Env, v.Order, v.Currency, v.Amount).Scan(&v.Payment)
			}
			if v.Active == v.Request {
				v.Status = state
			}
		}
		if errors.Is(e, sql.ErrNoRows) {
			v.Status = "MISSING"
			continue
		}
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}

// ImportSuccess delegates to the same guarded write and Outbox as callbacks.
func (s Store) ImportSuccess(ctx context.Context, kind string, c domain.Check) error {
	v, x := c.Local, c.Channel
	if x.Status != "SUCCEEDED" || x.No != v.No || x.Environment != s.Env || x.Amount != v.Amount || x.Request != v.Request || x.At.IsZero() {
		return domain.Invalid
	}
	if kind == domain.PaymentBill {
		r, ok, e := s.Claim(ctx, v.No, false)
		if e != nil {
			return e
		}
		if !ok {
			return domain.Conflict
		}
		if r.Request != x.Request || r.Amount != x.Amount || r.Order != x.Order || r.Currency != "CNY" {
			return domain.Mismatch
		}
		current, _, e := s.Apply(ctx, r, domain.Fact{Request: x.Request, Payment: x.No, Order: x.Order, Environment: x.Environment, Status: x.Status, Amount: x.Amount, At: x.At, Trades: x.Trades})
		if e == nil && current.Status != "SUCCEEDED" {
			return domain.Conflict
		}
		return e
	}
	return s.Within(ctx, func(t *sql.Tx) error {
		r, e := s.lockedRefund(ctx, t, v.No)
		if e != nil {
			return e
		}
		if r.Request != x.Request || r.Order != v.Order || r.Amount != x.Amount || r.Currency != "CNY" || r.Status != "PROCESSING" && r.Status != "UNKNOWN" {
			return domain.Conflict
		}
		_, e = s.applyRefund(ctx, t, r, domain.RefundOutcome{Request: x.Request, No: x.No, Status: x.Status, Amount: x.Amount, At: x.At})
		return e
	})
}

// Check the exact set of immutable receipts, including duplicate charges.
func (s Store) TradesMatch(ctx context.Context, c domain.Check) (bool, error) {
	v, x := c.Local, c.Channel
	rows, e := s.DB.QueryContext(ctx, "SELECT channel_trade_no,amount,paid_at,currency_code,order_no FROM payment_trade WHERE payment_no=? AND environment=? AND channel_code='MOCK'", v.No, s.Env)
	if e != nil {
		return false, e
	}
	defer rows.Close()
	expected := map[string]bool{}
	for _, id := range x.Trades {
		expected[id] = true
	}
	if len(expected) == 0 {
		return false, nil
	}
	for rows.Next() {
		var id, currency, order string
		var amount uint64
		var paid time.Time
		if e = rows.Scan(&id, &amount, &paid, &currency, &order); e != nil {
			return false, e
		}
		if !expected[id] || !paid.Equal(x.At) || amount != x.Amount || currency != v.Currency || order != v.Order {
			return false, nil
		}
		delete(expected, id)
	}
	return len(expected) == 0, rows.Err()
}

func (s Store) FinishChecks(ctx context.Context, b CheckBatch, checks []domain.Check, last string, delay time.Duration) error {
	return s.Within(ctx, func(tx *sql.Tx) error {
		if e := One(tx.ExecContext(ctx, "UPDATE payment_reconcile_cursor SET last_request=?,next_at=TIMESTAMPADD(MICROSECOND,?,UTC_TIMESTAMP(3)),token=NULL WHERE environment=? AND kind=? AND token=? AND next_at>UTC_TIMESTAMP(3)", last, delay.Microseconds(), s.Env, b.Kind, b.Token)); e != nil {
			return e
		}
		for _, c := range checks {
			v, x := c.Local, c.Channel
			no, order, request := v.No, v.Order, v.Request
			var a, h any
			if v.Status != "" {
				a = v.Amount
			} else {
				no, order, request = x.No, x.Order, x.Request
			}
			if x.Status != "" {
				h = x.Amount
			}
			res, e := tx.ExecContext(ctx, `INSERT INTO payment_reconcile_result(environment,kind,request_no,biz_no,order_no,local_status,channel_status,local_amount,channel_amount,reason,disposition,detected_at,checked_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,IF(?='MANUAL',UTC_TIMESTAMP(3),NULL),UTC_TIMESTAMP(3))
 ON DUPLICATE KEY UPDATE biz_no=VALUES(biz_no),order_no=VALUES(order_no),local_status=VALUES(local_status),channel_status=VALUES(channel_status),local_amount=VALUES(local_amount),channel_amount=VALUES(channel_amount),reason=VALUES(reason),disposition=VALUES(disposition),detected_at=COALESCE(detected_at,VALUES(detected_at)),checked_at=VALUES(checked_at)`, s.Env, b.Kind, request, no, order, v.Status, x.Status, a, h, c.Reason, c.Disposition, c.Disposition)
			if e != nil {
				return e
			}
			if _, e = res.RowsAffected(); e != nil {
				return e
			}
		}
		return nil
	})
}
