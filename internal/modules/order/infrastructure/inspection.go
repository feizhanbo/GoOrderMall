package infrastructure

import (
	"context"
	"ordersys/internal/modules/order/api"
)

func (s Store) OrderPage(ctx context.Context, after uint64, limit int) ([]api.OrderCheck, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	rows, e := s.DB.QueryContext(ctx, `SELECT id,order_no,status,COALESCE(winning_payment_no,''),payable_amount,paid_amount,refunded_amount,refunding_amount,currency_code,
 TIMESTAMPDIFF(MICROSECOND,COALESCE((SELECT created_at FROM order_status_log WHERE order_id=o.id AND to_status=o.status ORDER BY id DESC LIMIT 1),o.updated_at),UTC_TIMESTAMP(3)) DIV 1000,
 (SELECT COALESCE(SUM(refund_amount),0) FROM order_refund WHERE order_no=o.order_no AND refund_kind='USER' AND status='SUCCEEDED')
 FROM order_main o WHERE id>? AND order_type IN ('NORMAL','SECKILL') ORDER BY id LIMIT ?`, after, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []api.OrderCheck
	for rows.Next() {
		var v api.OrderCheck
		if e = rows.Scan(&v.ID, &v.No, &v.Status, &v.Winner, &v.Amount, &v.Paid, &v.Refunded, &v.Held, &v.Currency, &v.AgeMS, &v.Settled); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
