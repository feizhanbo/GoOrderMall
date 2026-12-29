package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/order/api"
)

func (s Store) PaymentOrder(ctx context.Context, uid uint64, no string) (api.Payable, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var o api.Payable
	var at sql.NullTime
	e := s.DB.QueryRowContext(ctx, "SELECT id,user_id,order_no,status,payable_amount,currency_code,payment_deadline FROM order_main WHERE order_no=? AND BINARY order_no=? AND user_id=? AND order_type IN ('NORMAL','SECKILL')", no, no, uid).Scan(&o.ID, &o.UserID, &o.No, &o.Status, &o.Amount, &o.Currency, &at)
	if errors.Is(e, sql.ErrNoRows) {
		return o, api.ErrMissing
	}
	o.Deadline = at.Time
	return o, e
}
