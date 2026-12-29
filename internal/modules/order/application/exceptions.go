package application

import (
	"context"
	"ordersys/internal/modules/order/domain"
	"ordersys/internal/shared/contract"
)

type Exception struct {
	Order   string             `json:"order_no"`
	Payment string             `json:"payment_no"`
	Kind    string             `json:"exception_type"`
	Status  string             `json:"status"`
	Refund  string             `json:"refund_no,omitempty"`
	Created contract.Timestamp `json:"created_at"`
}

func (s Recovery) Exceptions(ctx context.Context, no string, f domain.Filter) (contract.Page[Exception], error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	p := contract.Page[Exception]{Page: f.Page, PageSize: f.Size, Items: []Exception{}}
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return p, e
	}
	defer t.Rollback()
	var exists bool
	if e = t.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM order_main WHERE order_no=? AND BINARY order_no=? AND order_type IN ('NORMAL','SECKILL'))", no, no).Scan(&exists); e != nil {
		return p, e
	}
	if !exists {
		return p, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e = t.QueryRowContext(ctx, "SELECT COUNT(*) FROM order_payment_exception WHERE order_no=?", no).Scan(&p.Total); e != nil {
		return p, e
	}
	rows, e := t.QueryContext(ctx, `SELECT order_no,payment_no,exception_type,status,COALESCE(JSON_UNQUOTE(JSON_EXTRACT(detail,'$.refund_no')),''),created_at FROM order_payment_exception WHERE order_no=? ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, no, f.Size, (f.Page-1)*f.Size)
	if e != nil {
		return p, e
	}
	defer rows.Close()
	for rows.Next() {
		var x Exception
		if e = rows.Scan(&x.Order, &x.Payment, &x.Kind, &x.Status, &x.Refund, &x.Created.Time); e != nil {
			return p, e
		}
		p.Items = append(p.Items, x)
	}
	return p, rows.Err()
}
