package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	cart "ordersys/internal/modules/cart/api"
	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	point "ordersys/internal/modules/point/api"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
	"time"
)

type Recovery struct {
	db.Store
	Inventory inv.Service
	Points    point.Assets
	Cart      cart.Cleanup
}

func (s Recovery) Registrations() []tasks.Registration {
	return []tasks.Registration{
		s.assetTask(false), s.assetTask(true),
		{Type: db.Recover, Concurrency: 2, Timeout: s.Timeout, Handler: func(ctx context.Context, t tasks.Task) error {
			_, e := s.Resume(ctx, t.BizKey, t.TraceID)
			return tasks.Retryable(e)
		}},
		{Type: db.Cleanup, Concurrency: 2, Timeout: s.Timeout, Handler: func(ctx context.Context, t tasks.Task) error {
			m, xs, e := s.Load(ctx, t.BizKey)
			if e != nil {
				return tasks.Retryable(e)
			}
			if m.Deadline == nil {
				return tasks.Permanent(errors.New("order never payable"))
			}
			ids := map[uint64]uint64{}
			for _, x := range xs {
				ids[x.CartID] = x.Version
			}
			return tasks.Retryable(s.Cart.RemovePurchased(ctx, m.UID, ids))
		}},
	}
}

// Resume always queries the original business number before issuing a reserve.
func (s Recovery) Resume(ctx context.Context, no, trace string) (domain.Summary, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	m, xs, e := s.Load(ctx, no)
	if e != nil || m.Status != "CREATING" {
		return m.Summary, e
	}
	if m.Type == "SECKILL" {
		return s.resumeSeckill(ctx, m, xs, trace)
	}
	if m.Type != "NORMAL" {
		return m.Summary, domain.ErrUncertain
	}
	req := inv.ReserveRequest{BizType: inv.Normal, BizNo: no, UserID: m.UID}
	for _, x := range xs {
		req.Items = append(req.Items, inv.Line{SKU: x.SKU, Quantity: x.Quantity, Warehouse: inv.DefaultWarehouse})
	}
	res, e := s.Inventory.GetReservation(ctx, inv.Normal, no)
	if errors.Is(e, inv.ErrMissing) {
		res, e = s.Inventory.Reserve(ctx, req)
	}
	failure := ""
	if errors.Is(e, inv.ErrInsufficient) {
		if _, err := s.Inventory.GetReservation(ctx, inv.Normal, no); !errors.Is(err, inv.ErrMissing) {
			return m.Summary, domain.ErrUncertain
		}
		failure = "INVENTORY_INSUFFICIENT"
	} else if e != nil {
		return m.Summary, e
	} else {
		if res.Status == inv.Released && m.Used > 0 {
			return s.complete(ctx, m, xs, res.No, "POINT_INSUFFICIENT", trace, 0)
		}
		if res.Status != inv.Reserved || res.BizNo != no || res.No == "" || len(res.Items) != len(req.Items) {
			return m.Summary, domain.ErrUncertain
		}
		for i, x := range res.Items {
			if x != req.Items[i] {
				return m.Summary, domain.ErrUncertain
			}
		}
	}
	if failure == "" && m.Used > 0 {
		if s.Points == nil {
			return m.Summary, domain.ErrUncertain
		}
		v, err := s.Points.ByOrder(ctx, no)
		if errors.Is(err, point.ErrMissing) {
			v, err = s.Points.Freeze(ctx, m.UID, no, int64(m.Used))
		}
		if errors.Is(err, point.ErrInsufficient) {
			if e = s.Inventory.Release(ctx, res.No); e != nil {
				return m.Summary, e
			}
			failure = "POINT_INSUFFICIENT"
		} else if err != nil {
			return m.Summary, err
		} else if v.Status != "FROZEN" || v.User != m.UID || v.Points != int64(m.Used) || v.Order != no {
			return m.Summary, domain.ErrUncertain
		} else {
			m.Freeze = v.No
		}
	}
	return s.complete(ctx, m, xs, res.No, failure, trace, 30*time.Minute)
}
func (s Recovery) complete(ctx context.Context, m db.Record, xs []domain.Snapshot, reservation, failure, trace string, duration time.Duration) (domain.Summary, error) {
	no := m.No
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return m.Summary, e
	}
	defer t.Rollback()
	var status string
	if e = t.QueryRowContext(ctx, "SELECT status FROM order_main WHERE id=? FOR UPDATE", m.ID).Scan(&status); e != nil {
		return m.Summary, e
	}
	if status != "CREATING" {
		// Another recovery or the original submit committed first.
		if err := t.Rollback(); err != nil {
			return m.Summary, err
		}
		current, _, err := s.Load(ctx, no)
		return current.Summary, err
	}
	now := db.Now()
	if failure != "" {
		m.Status = "CREATE_FAILED"
		m.Failure = failure
		e = db.One(t.ExecContext(ctx, "UPDATE order_main SET status=?,create_failure_code=?,version=version+1 WHERE id=? AND status='CREATING'", m.Status, failure, m.ID))
	} else {
		m.Status = "PENDING_PAYMENT"
		m.Deadline = &contract.Timestamp{Time: now.Add(duration)}
		e = db.One(t.ExecContext(ctx, "UPDATE order_main SET status=?,reservation_no=?,point_freeze_no=NULLIF(?,''),payment_deadline=?,version=version+1 WHERE id=? AND status='CREATING'", m.Status, reservation, m.Freeze, m.Deadline.Time, m.ID))
		if e == nil {
			if m.Type == "SECKILL" {
				e = db.One(t.ExecContext(ctx, "UPDATE order_seckill_link SET reservation_no=? WHERE order_no=? AND reservation_no IS NULL", reservation, no))
			}
			if e == nil {
				e = s.created(ctx, t, m, reservation, trace, now)
			}
		}
		if e == nil && xs[0].CartID != 0 {
			e = s.Enqueue(ctx, t, db.Cleanup, no, trace, now)
		}
	}
	if e != nil {
		return m.Summary, e
	}
	if e = db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,trace_id,reason) VALUES(?,'CREATING',?,'SYSTEM',?,?)", m.ID, m.Status, trace, failure)); e != nil {
		return m.Summary, e
	}
	return m.Summary, t.Commit()
}
func (s Recovery) created(ctx context.Context, t *sql.Tx, m db.Record, res, trace string, at time.Time) error {
	id, e := db.Number()
	if e != nil {
		return e
	}
	uuid := id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-8" + id[17:20] + "-" + id[20:]
	payload, e := json.Marshal(map[string]any{"order_no": m.No, "user_id": strconv.FormatUint(m.UID, 10), "currency": "CNY", "payable_amount": m.Payable, "payment_deadline": m.Deadline, "reservation_no": res})
	if e != nil {
		return e
	}
	w, e := outbox.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	return w.Append(ctx, outbox.Record{RoutingKey: "order.created.v1", Envelope: event.Envelope{EventID: uuid, EventType: "OrderCreated", EventVersion: 1, OccurredAt: contract.Timestamp{Time: at}, Producer: "order", AggregateType: "Order", AggregateID: contract.ID(m.No), TraceID: trace, Payload: payload}})
}
