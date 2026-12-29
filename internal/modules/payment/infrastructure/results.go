package infrastructure

import (
	"context"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
)

func (s Store) Reconciliation(ctx context.Context, kind, no string) ([]api.ReconcileResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if no == "" || kind != domain.PaymentBill && kind != domain.RefundBill {
		return nil, domain.Invalid
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT request_no,biz_no,order_no,local_status,channel_status,reason,disposition,checked_at,CAST(local_amount AS CHAR),CAST(channel_amount AS CHAR),detected_at FROM payment_reconcile_result WHERE environment=? AND kind=? AND biz_no=? AND BINARY biz_no=? ORDER BY id", s.Env, kind, no, no)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []api.ReconcileResult
	for rows.Next() {
		var v api.ReconcileResult
		if e = rows.Scan(&v.Request, &v.No, &v.Order, &v.LocalStatus, &v.ChannelStatus, &v.Reason, &v.Disposition, &v.Checked, &v.LocalAmount, &v.ChannelAmount, &v.Detected); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
