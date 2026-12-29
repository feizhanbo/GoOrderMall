package application

import (
	"context"
	"encoding/json"
	"errors"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"time"
)

const MatchTask = "seckill.match.v1"
const ReturnTask = "seckill.return.v1"

type Feedback struct {
	Admission
	Orders interface {
		QueryByRequest(context.Context, string) (order.SeckillOrder, error)
		RequestForOrder(context.Context, string) (string, error)
	}
}
type match struct {
	Request     string `json:"request_no"`
	Order       string `json:"order_no"`
	Reservation string `json:"reservation_no"`
	Epoch       uint64 `json:"epoch,string"`
}

func (s Feedback) enqueue(t db.Tx, kind, key, trace string, m match) error {
	w, e := tasks.Bind(t.Tx, s.Timeout)
	if e != nil {
		return e
	}
	no, e := identifier()
	if e != nil {
		return e
	}
	raw, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if trace == "" {
		trace = m.Request
	}
	_, _, e = w.Enqueue(t.Ctx, tasks.Request{Type: kind, No: no, Key: kind + ":" + key, BizKey: m.Request, Payload: raw, TraceID: trace, NextRunAt: time.Now().UTC(), MaxAttempts: 10})
	return e
}
func (s Feedback) ConsumeFact(ctx context.Context, env event.Envelope) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var m match
	if env.Validate() != nil || env.EventVersion != 1 || json.Unmarshal(env.Payload, &m) != nil || m.Order == "" || m.Reservation == "" {
		return tasks.Permanent(api.ErrInvalid)
	}
	switch env.EventType {
	case "OrderClosed", "OrderPaid":
		if env.Producer != "order" || env.AggregateType != "Order" || string(env.AggregateID) != m.Order {
			return tasks.Permanent(api.ErrInvalid)
		}
	case "InventoryReservationReleased":
		if env.Producer != "inventory" || env.AggregateType != "InventoryReservation" || string(env.AggregateID) != m.Reservation {
			return tasks.Permanent(api.ErrInvalid)
		}
	default:
		return tasks.Permanent(api.ErrInvalid)
	}
	req, e := s.Orders.RequestForOrder(ctx, m.Order)
	if e != nil || req == "" {
		return e
	}
	m.Request = req
	m.Epoch = 0
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		in, err := inbox.Bind(t.Tx, s.Timeout)
		if err != nil {
			return err
		}
		_, err = in.Process(ctx, "seckill.feedback.v1", env, func(context.Context) error {
			return s.enqueue(t, MatchTask, env.EventID, env.TraceID, m)
		})
		return err
	})
}
func (s Feedback) Jobs() []tasks.Registration {
	fn := func(ctx context.Context, j tasks.Task) error {
		ctx, cancel := context.WithTimeout(ctx, s.Timeout)
		defer cancel()
		var m match
		if json.Unmarshal(j.Payload, &m) != nil || m.Request == "" || m.Request != j.BizKey {
			return tasks.Permanent(api.ErrInvalid)
		}
		if j.Type == ReturnTask {
			return tasks.Retryable(s.restore(ctx, m))
		}
		return tasks.Retryable(s.resolve(ctx, m))
	}
	return []tasks.Registration{{Type: MatchTask, Handler: fn}, {Type: ReturnTask, Handler: fn}}
}
func (s Feedback) resolve(ctx context.Context, m match) error {
	o, e := s.Orders.QueryByRequest(ctx, m.Request)
	if e != nil {
		return e
	}
	v, e := s.Inventory.QueryReservation(ctx, m.Request)
	if e != nil {
		return e
	}
	if o.No != m.Order || v.OrderNo != m.Order || o.Reservation != m.Reservation || v.No != m.Reservation || v.RequestNo != m.Request {
		return api.ErrConflict
	}
	target := api.Purchased
	switch o.Status {
	case "CLOSED":
		if v.Status != inv.Released {
			return pending
		}
		target = api.Released
	case "PAID", "REFUNDING", "PARTIALLY_REFUNDED", "REFUNDED":
		if v.Status != inv.Confirmed {
			return pending
		}
	default:
		return pending
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		if err := t.Unpaused(v.SessionID); err != nil {
			return err
		}
		r, err := t.Request(m.Request, 0, 0, "", true)
		if err != nil {
			return err
		}
		if r.Status != "ORDER_CREATED" || r.Order != o.No || v.UserID != r.User || v.SessionID != r.Session || v.SKU != r.SKU || v.Quantity != uint64(r.Quantity) {
			return pending
		}
		op, err := t.Operation(r.No, true)
		if err != nil {
			return err
		}
		if op.Status == target && op.OrderNo == o.No {
			return nil
		}
		if _, err = t.Finish(r.No, o.No, target); err != nil {
			return err
		}
		if target == api.Released {
			if err = t.One("UPDATE seckill_request SET return_pending=1 WHERE request_no=? AND return_pending=0", r.No); err != nil {
				return err
			}
			m.Epoch = r.Epoch
			return s.enqueue(t, ReturnTask, r.No+":"+number(r.Epoch), r.Trace, m)
		}
		return nil
	})
}
func (s Feedback) restore(ctx context.Context, m match) error {
	r, e := s.lookup(ctx, api.Request{No: m.Request})
	if e != nil {
		return e
	}
	var active bool
	e = s.Store.Within(ctx, false, func(t db.Tx) error {
		if err := t.Unpaused(r.Session); err != nil {
			return err
		}
		a, v, _, err := t.Offer(r.Session, r.SKU, false)
		if err != nil {
			return err
		}
		op, err := t.Operation(r.No, false)
		if err != nil {
			return err
		}
		if op.Status != api.Released || op.OrderNo != m.Order {
			return api.ErrState
		}
		at, err := t.Now()
		if err != nil {
			return err
		}
		active = a.Status != "DISABLED" && v.Enabled && v.Epoch == m.Epoch && r.Epoch == m.Epoch && at.Before(v.End.Time)
		return nil
	})
	if e != nil {
		return e
	}
	if active {
		code, e := s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "return")
		if e != nil {
			return e
		}
		if code != "" {
			return errors.New("seckill return not confirmed")
		}
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		var outstanding bool
		if err := t.QueryRowContext(ctx, "SELECT return_pending FROM seckill_request WHERE request_no=? FOR UPDATE", r.No).Scan(&outstanding); err != nil {
			return err
		}
		if !outstanding {
			return nil
		}
		return t.One("UPDATE seckill_request SET return_pending=0 WHERE request_no=? AND return_pending=1", r.No)
	})
}
