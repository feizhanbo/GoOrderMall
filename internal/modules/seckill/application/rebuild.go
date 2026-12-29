package application

import (
	"context"
	"errors"
	"fmt"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"time"
)

type cut struct {
	a        api.Activity
	v        api.Session
	active   bool
	requests []api.Request
	limits   map[string]api.Operation
	baseline db.Baseline
}

func (s Consumer) freeze(ctx context.Context, id uint64) (c cut, e error) {
	c.limits = map[string]api.Operation{}
	c.baseline = db.Baseline{Counts: map[string]uint64{}, Marks: map[string]string{}}
	e = s.Store.Within(ctx, false, func(t db.Tx) error {
		parent, err := t.Parent(id)
		if err != nil {
			return err
		}
		c.a, err = t.Activity(parent, true)
		if err != nil {
			return err
		}
		if !c.a.Published {
			return api.ErrState
		}
		list, err := t.Sessions(parent)
		if err != nil {
			return err
		}
		for _, v := range list {
			if v.ID == id {
				c.v = v
			}
		}
		if c.v.ID == 0 {
			return api.ErrMissing
		}
		now, err := t.Now()
		if err != nil {
			return err
		}
		c.active = c.a.Status != "DISABLED" && now.Before(c.v.End.Time) && c.v.Status != "CLOSED"
		c.v.Epoch++
		if err = t.One(`UPDATE seckill_session SET admission_enabled=0,epoch=epoch+1,rebuild_until=?
 WHERE id=? AND epoch=? AND settled_at IS NULL AND (rebuild_until IS NULL OR rebuild_until<=UTC_TIMESTAMP(3))`, now.Add(time.Minute), id, c.v.Epoch-1); err != nil {
			return err
		}
		if _, err = t.ExecContext(ctx, `UPDATE seckill_request SET status='REJECTED',failure_code='SECKILL_VERSION_CONFLICT',version=version+1,locked_until=NULL WHERE session_id=? AND status='PREPARED'`, id); err != nil {
			return err
		}
		if _, err = t.ExecContext(ctx, `UPDATE seckill_request SET status='ACCEPTED',version=version+1,locked_until=NULL WHERE session_id=? AND status='PROCESSING'`, id); err != nil {
			return err
		}
		return nil
	})
	return
}
func (s Consumer) snapshot(ctx context.Context, c *cut) error {
	return s.Store.Within(ctx, true, func(t db.Tx) error {
		rows, err := t.QueryContext(ctx, "SELECT request_no FROM seckill_request WHERE session_id=? AND status NOT IN ('REJECTED','PREPARED') ORDER BY id", c.v.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		var nos []string
		for rows.Next() {
			var no string
			if err = rows.Scan(&no); err != nil {
				return err
			}
			nos = append(nos, no)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for _, no := range nos {
			r, err := t.Request(no, 0, 0, "", false)
			if err != nil {
				return err
			}
			op, err := t.Operation(no, false)
			if err != nil {
				return err
			}
			if op.UserID != r.User || op.SessionID != r.Session || op.SKU != r.SKU || op.Quantity != r.Quantity || r.Version != c.v.Version {
				return api.ErrConflict
			}
			c.requests = append(c.requests, r)
			c.limits[no] = op
			if op.Status != api.Released {
				key := fmt.Sprintf("%d:user:%d", r.SKU, r.User)
				c.baseline.Counts[key] += uint64(r.Quantity)
				c.baseline.Marks[no] = "HELD"
			} else {
				c.baseline.Marks[no] = "VOID"
			}
		}
		rows, err = t.QueryContext(ctx, "SELECT sku_id,user_id,reserved_qty+purchased_qty,limit_qty FROM seckill_user_quota WHERE session_id=?", c.v.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		matched := 0
		for rows.Next() {
			var sku, uid, total, limit uint64
			if err = rows.Scan(&sku, &uid, &total, &limit); err != nil {
				return err
			}
			key := fmt.Sprintf("%d:user:%d", sku, uid)
			if total > limit || c.baseline.Counts[key] != total {
				return api.ErrConflict
			}
			if total != 0 {
				matched++
			}
		}
		if matched != len(c.baseline.Counts) {
			return api.ErrConflict
		}
		return rows.Err()
	})
}

func (s Consumer) Rebuild(ctx context.Context, id uint64) error {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	c, e := s.freeze(ctx, id)
	if e != nil {
		return e
	}
	if e = s.snapshot(ctx, &c); e != nil {
		return e
	}
	index := map[uint64]int{}
	for i, x := range c.v.Items {
		q, err := s.Inventory.QueryQuota(ctx, quotaKey(c.v, x))
		if err != nil {
			return err
		}
		if q.Total != x.Quantity || c.active && q.Status != inv.QuotaOpen {
			return api.ErrConflict
		}
		c.baseline.Quotas = append(c.baseline.Quotas, q)
		index[x.SKU] = i
	}
	for _, r := range c.requests {
		i, ok := index[r.SKU]
		if !ok {
			return api.ErrConflict
		}
		q := &c.baseline.Quotas[i]
		op := c.limits[r.No]
		o, oe := s.Orders.QueryByRequest(ctx, r.No)
		if oe != nil && !errors.Is(oe, order.ErrRequestMissing) {
			return oe
		}
		v, ve := s.Inventory.QueryReservation(ctx, r.No)
		if ve != nil && !errors.Is(ve, inv.ErrMissing) {
			return ve
		}
		if ve == nil && (oe != nil || v.OrderNo != o.No || v.QuotaKey != q.QuotaKey || v.UserID != r.User || v.Quantity != uint64(r.Quantity) || o.Reservation != "" && o.Reservation != v.No) {
			return api.ErrConflict
		}
		if r.Status == "ACCEPTED" {
			if op.Status != api.Held {
				return api.ErrConflict
			}
			c.baseline.Queue = append(c.baseline.Queue, r)
		} else if r.Status == "ORDER_CREATED" {
			if oe != nil || ve != nil || r.Order != o.No || o.Deadline == nil {
				return api.ErrConflict
			}
		} else if op.Status != api.Released || oe != nil || o.Status != "CREATE_FAILED" || ve != nil || v.Status != inv.Rejected {
			return api.ErrConflict
		}
		if op.Status == api.Purchased && (ve != nil || v.Status != inv.Confirmed || op.OrderNo != o.No || o.Status != "PAID" && o.Status != "REFUNDING" && o.Status != "REFUNDED" && o.Status != "PARTIALLY_REFUNDED") {
			return api.ErrConflict
		}
		if op.Status == api.Released && (ve != nil || op.OrderNo != o.No || !(v.Status == inv.Released && o.Status == "CLOSED" || v.Status == inv.Rejected && o.Status == "CREATE_FAILED")) {
			return api.ErrConflict
		}
		// A return can already be visible to Inventory while the closing fact
		// has not yet released the user's durable hold.
		if op.Status == api.Held && (ve != nil || v.Status == inv.Released || v.Status == inv.Rejected) {
			if q.Status == inv.QuotaOpen {
				if q.Available < uint64(r.Quantity) {
					return api.ErrConflict
				}
				q.Available -= uint64(r.Quantity)
			}
		}
	}
	if e = s.Cache.Restore(ctx, c.a, c.v, c.baseline); e != nil {
		return e
	}
	for _, q := range c.baseline.Quotas {
		current, err := s.Inventory.QueryQuota(ctx, q.QuotaKey)
		if err != nil {
			return err
		}
		if current.Version != q.Version {
			return api.ErrVersion
		}
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		if err := t.One(`UPDATE seckill_session SET admission_enabled=IF(end_at>UTC_TIMESTAMP(3),?,0),rebuild_until=NULL
 WHERE id=? AND epoch=? AND rebuild_until>UTC_TIMESTAMP(3)`, c.active, id, c.v.Epoch); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `UPDATE seckill_request SET epoch=?,version=version+1 WHERE session_id=? AND status NOT IN ('REJECTED','PREPARED')`, c.v.Epoch, id)
		return err
	})
}
