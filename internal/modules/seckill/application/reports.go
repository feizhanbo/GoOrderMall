package application

import (
	"context"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/shared/contract"
	"strings"
)

type Filter struct {
	Session, Page, Size, Offset uint64
	Request, Status             string
}
type Entry struct {
	Session  uint64     `json:"session_id,string"`
	User     uint64     `json:"user_id,string"`
	SKU      uint64     `json:"sku_id,string"`
	Quantity uint32     `json:"quantity"`
	Result   api.Result `json:"result"`
}

func (s Campaigns) Requests(ctx context.Context, f Filter) (p contract.Page[Entry], e error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	p.Page = f.Page
	p.PageSize = f.Size
	p.Items = []Entry{}
	where := " FROM seckill_request WHERE status IN ('ACCEPTED','PROCESSING','ORDER_CREATED','FAILED','COMPENSATED')"
	var args []any
	if f.Session != 0 {
		where += " AND session_id=?"
		args = append(args, f.Session)
	}
	if f.Request != "" {
		where += " AND request_no=?"
		args = append(args, f.Request)
	}
	if f.Status != "" {
		where += " AND status=?"
		args = append(args, f.Status)
	}
	e = s.Store.Within(ctx, true, func(t db.Tx) error {
		if err := t.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&p.Total); err != nil {
			return err
		}
		rows, err := t.QueryContext(ctx, "SELECT session_id,user_id,sku_id,quantity,request_no,status,COALESCE(order_no,''),COALESCE(failure_code,''),updated_at"+where+" ORDER BY id DESC LIMIT ? OFFSET ?", append(args, f.Size, f.Offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r api.Request
			if err = rows.Scan(&r.Session, &r.User, &r.SKU, &r.Quantity, &r.No, &r.Status, &r.Order, &r.Failure, &r.Updated); err != nil {
				return err
			}
			out, err := result(r)
			if err != nil {
				return err
			}
			p.Items = append(p.Items, Entry{r.Session, r.User, r.SKU, r.Quantity, out})
		}
		return rows.Err()
	})
	return
}
func (s Campaigns) Metrics(ctx context.Context, id uint64) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	out := map[string]any{"session_id": number(id), "accepted": 0, "processing": 0, "order_created": 0, "failed": 0, "compensated": 0}
	var v api.Session
	e := s.Store.Within(ctx, true, func(t db.Tx) error {
		if _, err := t.Parent(id); err != nil {
			return err
		}
		v.ID = id
		if err := t.QueryRowContext(ctx, "SELECT IF(close_epoch=epoch,epoch-1,epoch) FROM seckill_session WHERE id=?", id).Scan(&v.Epoch); err != nil {
			return err
		}
		now, err := t.Now()
		if err != nil {
			return err
		}
		out["as_of"] = contract.Timestamp{Time: now}
		rows, err := t.QueryContext(ctx, "SELECT status,COUNT(*) FROM seckill_request WHERE session_id=? GROUP BY status", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var status string
			var n uint64
			if err = rows.Scan(&status, &n); err != nil {
				return err
			}
			if k := strings.ToLower(status); out[k] != nil {
				out[k] = n
			}
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	out["pending"], e = s.Cache.Pending(ctx, v)
	return out, e
}
