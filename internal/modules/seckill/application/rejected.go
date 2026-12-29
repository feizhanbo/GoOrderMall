package application

import (
	"context"
	"encoding/json"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/tasks"
)

// Only a durable Inventory refusal and a terminal Order decision can release HELD.
func (s Consumer) failed(ctx context.Context, w work, o order.SeckillOrder) error {
	r := w.request
	v, e := s.Inventory.QueryReservation(ctx, r.No)
	if e != nil {
		return e
	}
	if v.Status != inv.Rejected || v.OrderNo != o.No || v.RequestNo != r.No || v.SessionID != r.Session || v.UserID != r.User || v.SKU != r.SKU || v.Quantity != uint64(r.Quantity) {
		return api.ErrState
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		at, err := t.Now()
		if err != nil {
			return err
		}
		if err = t.One(`UPDATE seckill_request SET status='FAILED',failure_code='INVENTORY_INSUFFICIENT',processed_at=?,locked_until=NULL,version=version+1
 WHERE request_no=? AND status='PROCESSING' AND version=? AND locked_until>UTC_TIMESTAMP(3)`, at, r.No, w.fence); err != nil {
			return err
		}
		if _, err = t.Finish(r.No, o.No, api.Released); err != nil {
			return err
		}
		writer, err := tasks.Bind(t.Tx, s.Timeout)
		if err != nil {
			return err
		}
		no, err := identifier()
		if err != nil {
			return err
		}
		payload, err := json.Marshal(map[string]string{"request_no": r.No})
		if err != nil {
			return err
		}
		_, _, err = writer.Enqueue(ctx, tasks.Request{Type: VerifyTask, Key: "seckill.undo:" + r.No + ":" + number(r.Epoch), No: no, BizKey: r.No, Payload: payload, TraceID: r.Trace, NextRunAt: at, MaxAttempts: 10})
		return err
	})
}

// Only undo a refused creation on its original active epoch. Closed epochs
// stay isolated for the end-of-session reconciliation flow.
func (s Admission) undoFailed(ctx context.Context, r api.Request) error {
	var active bool
	e := s.Store.Within(ctx, false, func(t db.Tx) error {
		if err := t.Unpaused(r.Session); err != nil {
			return err
		}
		a, v, _, err := t.Offer(r.Session, r.SKU, false)
		if err != nil {
			return err
		}
		now, err := t.Now()
		if err != nil {
			return err
		}
		active = v.Enabled && a.Status != "DISABLED" && v.Epoch == r.Epoch && now.Before(v.End.Time)
		return nil
	})
	if e != nil {
		return e
	}
	if active {
		_, e = s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "return")
	}
	if e != nil {
		return e
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		current, err := t.Request(r.No, 0, 0, "", true)
		if err != nil {
			return err
		}
		if current.Status == "COMPENSATED" {
			return nil
		}
		if current.Epoch != r.Epoch {
			return api.ErrVersion
		}
		return t.One("UPDATE seckill_request SET status='COMPENSATED',compensated_at=UTC_TIMESTAMP(3),version=version+1 WHERE request_no=? AND status='FAILED' AND epoch=?", r.No, r.Epoch)
	})
}
