package infrastructure

import (
	"context"
	"ordersys/internal/modules/order/api"
	"strings"
)

func (s Store) Funds(ctx context.Context, nos []string) (map[string]api.Funds, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	out := map[string]api.Funds{}
	if len(nos) == 0 {
		return out, nil
	}
	args := make([]any, len(nos))
	for i, no := range nos {
		args[i] = no
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT order_no,payable_amount,currency_code,paid_amount,COALESCE(winning_payment_no,''),status FROM order_main WHERE order_no IN ("+strings.Repeat("?,", len(nos)-1)+"?)", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var no string
		var v api.Funds
		if e = rows.Scan(&no, &v.Amount, &v.Currency, &v.Paid, &v.Winner, &v.Status); e != nil {
			return nil, e
		}
		out[no] = v
	}
	return out, rows.Err()
}

func (s Store) RefundFunds(ctx context.Context, nos []string) (map[string]api.RefundFunds, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	result := map[string]api.RefundFunds{}
	if len(nos) == 0 {
		return result, nil
	}
	args := make([]any, len(nos))
	for i, no := range nos {
		args[i] = no
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT refund_no,order_no,payment_no,status,refund_amount FROM order_refund WHERE refund_no IN ("+strings.Repeat("?,", len(nos)-1)+"?)", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var no string
		var v api.RefundFunds
		if e = rows.Scan(&no, &v.Order, &v.Payment, &v.Status, &v.Amount); e != nil {
			return nil, e
		}
		result[no] = v
	}
	return result, rows.Err()
}
