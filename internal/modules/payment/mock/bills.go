package mock

import (
	"context"
	"ordersys/internal/modules/payment/domain"
)

// Bills reads provider records independently of local attempts. No dispatch,
// channel close or scenario trigger is performed by a statement read.
func (c Channel) Bills(ctx context.Context, kind, after string, size int) ([]domain.Bill, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	query := `SELECT request_no,payment_no,order_no,amount,status,occurred_at,COALESCE(scenario,'') FROM payment_mock_channel`
	if kind == domain.RefundBill {
		query = `SELECT request_no,refund_no,'',amount,IF(due_at<=UTC_TIMESTAMP(3),'SUCCEEDED',status),IF(due_at<=UTC_TIMESTAMP(3),due_at,occurred_at),'' FROM payment_mock_refund`
	}
	rows, e := c.DB.QueryContext(ctx, query+" WHERE environment=? AND BINARY request_no>? ORDER BY BINARY request_no LIMIT ?", c.Env, after, size)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var result []domain.Bill
	for rows.Next() {
		var b domain.Bill
		var scenario string
		b.Environment = c.Env
		if e = rows.Scan(&b.Request, &b.No, &b.Order, &b.Amount, &b.Status, &b.At, &scenario); e != nil {
			return nil, e
		}
		if kind == domain.PaymentBill && b.Status == "SUCCEEDED" {
			b.Trades = []string{"T" + b.Request}
			if scenario == "DOUBLE_CHARGE" {
				b.Trades = append(b.Trades, "X"+b.Request)
			}
		}
		result = append(result, b)
	}
	return result, rows.Err()
}
