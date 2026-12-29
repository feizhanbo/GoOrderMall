package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
)

func (s Store) Charges(ctx context.Context, no string) ([]api.Succeeded, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT order_no,payment_no,channel_trade_no,amount,currency_code,paid_at,environment FROM payment_trade WHERE order_no=? ORDER BY id`, no)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []api.Succeeded
	for rows.Next() {
		var x api.Succeeded
		var env string
		if e = rows.Scan(&x.Order, &x.Payment, &x.Trade, &x.Amount, &x.Currency, &x.Paid.Time, &env); e != nil {
			return nil, e
		}
		if env != s.Env {
			return nil, domain.Conflict
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Only the durable SYSTEM order is created here. Channel execution is separate.
func (s Store) RegisterReversal(ctx context.Context, no, payment, trade string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var refund string
	err := s.Within(ctx, func(t *sql.Tx) error {
		var id, uid, pid, oid, amount uint64
		e := t.QueryRowContext(ctx, `SELECT x.id,p.user_id,p.id,p.order_id,x.amount FROM payment_trade x JOIN payment_order p ON p.payment_no=x.payment_no AND p.order_no=x.order_no WHERE x.order_no=? AND x.payment_no=? AND x.channel_trade_no=? AND x.environment=? AND x.channel_code='MOCK' AND x.merchant_no=? AND x.currency_code='CNY' FOR UPDATE`, no, payment, trade, s.Env, domain.Merchant).Scan(&id, &uid, &pid, &oid, &amount)
		if e != nil {
			return e
		}
		key := fmt.Sprintf("SYSTEM:%d", id)
		var held uint64
		e = t.QueryRowContext(ctx, "SELECT refund_no,refund_amount FROM payment_refund WHERE source_trade_id=? AND refund_kind='SYSTEM' AND idempotency_key=? FOR UPDATE", id, key).Scan(&refund, &held)
		if e == nil {
			if held != amount {
				return domain.Conflict
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e = t.QueryRowContext(ctx, "SELECT COALESCE(SUM(refund_amount),0) FROM payment_refund WHERE source_trade_id=? AND status NOT IN ('FAILED','REJECTED')", id).Scan(&held); e != nil {
			return e
		}
		if held != 0 || amount == 0 {
			return domain.Conflict
		}
		refund, e = domain.Number()
		if e != nil {
			return e
		}
		digest := sha256.Sum256([]byte(key))
		return One(t.ExecContext(ctx, `INSERT INTO payment_refund(refund_no,user_id,refund_kind,request_digest,source_trade_id,payment_id,order_id,order_no,refund_amount,idempotency_key,reason) VALUES(?,?,'SYSTEM',?,?,?,?,?,?,?,'NON_FULFILLMENT')`, refund, uid, digest[:], id, pid, oid, no, amount, key))
	})
	return refund, err
}
