package infrastructure

import (
	"context"
	"ordersys/internal/modules/payment/api"
	"strings"
)

func (s Store) PaymentFacts(ctx context.Context, nos []string) (map[string]api.PaymentCheck, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	out := map[string]api.PaymentCheck{}
	if len(nos) == 0 {
		return out, nil
	}
	args := make([]any, len(nos))
	for i, n := range nos {
		args[i] = n
	}
	params := "(" + strings.Repeat("?,", len(nos)-1) + "?)"
	rows, e := s.DB.QueryContext(ctx, "SELECT order_no,payment_no,status,amount,paid_amount,currency_code FROM payment_order WHERE order_no IN "+params, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var no string
		var p api.PaymentAmount
		if e = rows.Scan(&no, &p.No, &p.Status, &p.Amount, &p.Paid, &p.Currency); e != nil {
			return nil, e
		}
		v := out[no]
		if v.Attempts == nil {
			v.Attempts = map[string]api.PaymentAmount{}
		}
		v.Attempts[p.No] = p
		out[no] = v
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	refunds, e := s.DB.QueryContext(ctx, "SELECT order_no,SUM(refund_amount) FROM payment_refund WHERE refund_kind='USER' AND status='SUCCEEDED' AND order_no IN "+params+" GROUP BY order_no", args...)
	if e != nil {
		return nil, e
	}
	defer refunds.Close()
	for refunds.Next() {
		var no string
		var sum uint64
		if e = refunds.Scan(&no, &sum); e != nil {
			return nil, e
		}
		v := out[no]
		v.Refunded = sum
		out[no] = v
	}
	return out, refunds.Err()
}
