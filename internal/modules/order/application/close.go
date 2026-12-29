package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

type Closing struct {
	Recovery
	Payments pay.Closing
}

func (s Closing) Registration() tasks.Registration {
	return tasks.Registration{Type: closeTask, Concurrency: 2, Timeout: s.Timeout, Handler: func(ctx context.Context, t tasks.Task) error {
		err := s.Finish(ctx, t.BizKey, t.TraceID)
		if errors.Is(err, domain.ErrUncertain) {
			return tasks.Uncertain(err)
		}
		return tasks.Retryable(err)
	}}
}
func (s Closing) Wake(ctx context.Context, e event.Envelope) error {
	if e.Validate() != nil || e.Producer != "order" || e.AggregateType != "Order" || e.EventType != "OrderCloseRequested" || e.EventVersion != 1 {
		return tasks.Permanent(domain.Invalid)
	}
	var x struct {
		Order string `json:"order_no"`
	}
	if json.Unmarshal(e.Payload, &x) != nil || x.Order != string(e.AggregateID) {
		return tasks.Permanent(domain.Invalid)
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	t, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	in, err := inbox.Bind(t, s.Timeout)
	if err != nil {
		return err
	}
	_, err = in.Process(ctx, "order.close.requested.v1", e, func(ctx context.Context) error {
		var state string
		if err := t.QueryRowContext(ctx, "SELECT status FROM order_main WHERE order_no=? AND BINARY order_no=? FOR UPDATE", x.Order, x.Order).Scan(&state); err != nil {
			return err
		}
		if state != "CLOSING" {
			return nil
		}
		return s.Enqueue(ctx, t, closeTask, x.Order, e.TraceID, db.Now())
	})
	if err != nil {
		return err
	}
	return t.Commit()
}

func (s Closing) reservation(ctx context.Context, m db.Record, res string, items []domain.Snapshot) (string, error) {
	no := m.No
	if m.Type == "SECKILL" {
		return s.quotaStatus(ctx, m, res, items, false)
	}
	v, e := s.Inventory.GetReservation(ctx, inv.Normal, no)
	if e != nil {
		return "", e
	}
	if v.No != res || res == "" || v.BizNo != no || len(v.Items) != len(items) || len(items) == 0 {
		return "", domain.ErrUncertain
	}
	for i, x := range items {
		if v.Items[i] != (inv.Line{SKU: x.SKU, Quantity: x.Quantity, Warehouse: inv.DefaultWarehouse}) {
			return "", domain.ErrUncertain
		}
	}
	return v.Status, nil
}

func (s Closing) Finish(ctx context.Context, no, trace string) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	m, items, e := s.Load(ctx, no)
	if e != nil || m.Status != "CLOSING" || (m.Type != "NORMAL" && m.Type != "SECKILL") {
		return e
	}
	var phase, res, why string
	if e = s.DB.QueryRowContext(ctx, "SELECT release_phase,reservation_no,close_reason FROM order_main WHERE id=?", m.ID).Scan(&phase, &res, &why); e != nil {
		return e
	}
	if phase == "DONE" {
		return nil
	}
	result, e := s.Payments.Settle(ctx, no)
	if e != nil {
		return e
	}
	switch result.Status {
	case "CLOSED", "FAILED":
	case "SUCCEEDED":
		if len(result.Charges) == 0 {
			return domain.ErrUncertain
		}
	default:
		return domain.ErrUncertain
	}
	held, e := s.reservation(ctx, m, res, items)
	if e != nil {
		return e
	}
	if held != inv.Reserved && !(phase == "STARTED" && held == inv.Released) {
		return domain.ErrUncertain
	}
	consumer := PaidConsumer{Store: s.Store, Trades: s.Payments}
	for _, x := range result.Charges {
		if x.Order != no {
			return domain.ErrUncertain
		}
		winner, e := s.Payments.Winner(ctx, x)
		if e != nil {
			return e
		}
		id, e := db.Number()
		if e != nil {
			return e
		}
		t, e := s.DB.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		if e = consumer.applyCharge(ctx, t, x, winner, id, trace, res); e != nil {
			t.Rollback()
			return e
		}
		if e = t.Commit(); e != nil {
			return e
		}
	}
	if e = s.Reverse(ctx, no); e != nil {
		return e
	}
	// Serialize against recovery and against the payment consumer inserting exceptions.
	proceed, e := s.advance(ctx, m, res, why, trace, false)
	if e != nil || !proceed {
		return e
	}
	if held != inv.Released {
		if m.Type == "SECKILL" {
			_, e = s.quotaStatus(ctx, m, res, items, true)
		} else {
			e = s.Inventory.Release(ctx, res)
		}
		if e != nil {
			return e
		}
	}
	held, e = s.reservation(ctx, m, res, items)
	if e != nil {
		return e
	}
	if held != inv.Released {
		return domain.ErrUncertain
	}
	if m.Used > 0 {
		if s.Points == nil || m.Freeze == "" {
			return domain.ErrUncertain
		}
		if _, e = s.Points.Release(ctx, m.Freeze); e != nil {
			return e
		}
	}
	_, e = s.advance(ctx, m, res, why, trace, true)
	return e
}
func (s Closing) advance(ctx context.Context, m db.Record, res, why, trace string, done bool) (bool, error) {
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer t.Rollback()
	var state, phase string
	if e = t.QueryRowContext(ctx, "SELECT status,release_phase FROM order_main WHERE id=? AND reservation_no=? AND close_reason=? FOR UPDATE", m.ID, res, why).Scan(&state, &phase); e != nil {
		return false, e
	}
	if state != "CLOSING" {
		return false, nil
	}
	var open bool
	if e = t.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM order_payment_exception WHERE order_no=? AND status='OPEN')", m.No).Scan(&open); e != nil {
		return false, e
	}
	if open {
		return false, domain.ErrUncertain
	}
	if !done {
		if phase == "STARTED" {
			return true, nil
		}
		if e = db.One(t.ExecContext(ctx, "UPDATE order_main SET release_phase='STARTED',version=version+1 WHERE id=? AND status='CLOSING' AND release_phase='NONE'", m.ID)); e != nil {
			return false, e
		}
		return true, t.Commit()
	}
	at := contract.Timestamp{Time: db.Now()}
	if e = db.One(t.ExecContext(ctx, "UPDATE order_main SET status='CLOSED',release_phase='DONE',closed_at=?,version=version+1 WHERE id=? AND status='CLOSING' AND release_phase='STARTED'", at.Time, m.ID)); e != nil {
		return false, e
	}
	if e = db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,trace_id,reason) VALUES(?,'CLOSING','CLOSED','SYSTEM',?,?)", m.ID, trace, why)); e != nil {
		return false, e
	}
	if e = s.emitClose(ctx, t, m.No, m.UID, res, why, trace, &at); e != nil {
		return false, e
	}
	return false, t.Commit()
}

// Replays after a lost registration response use the same source trade.
func (s Closing) Reverse(ctx context.Context, no string) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	for {
		var id uint64
		var payment, trade string
		e := s.DB.QueryRowContext(ctx, "SELECT id,payment_no,channel_trade_no FROM order_payment_exception WHERE order_no=? AND status='OPEN' ORDER BY id LIMIT 1", no).Scan(&id, &payment, &trade)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		refund, e := s.Payments.RegisterReversal(ctx, no, payment, trade)
		if e != nil {
			return e
		}
		if refund == "" {
			return domain.ErrUncertain
		}
		r, e := s.DB.ExecContext(ctx, "UPDATE order_payment_exception SET status='REFUND_CREATED',detail=JSON_OBJECT('refund_no',?) WHERE id=? AND status='OPEN'", refund, id)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n > 1 {
			return domain.ErrUncertain
		}
	}
}

// Scan keysets in bounded pages so an unresolved payment cannot starve later orders.
func (s Closing) Scan(ctx context.Context, after uint64) (uint64, error) {
	scanCtx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	rows, e := s.DB.QueryContext(scanCtx, `SELECT id,order_no,status FROM order_main WHERE id>? AND order_type IN ('NORMAL','SECKILL') AND
 ((status='PENDING_PAYMENT' AND payment_deadline<=UTC_TIMESTAMP(3)) OR status='CLOSING' OR (status='CREATING' AND updated_at<=?))
 UNION DISTINCT
 SELECT o.id,o.order_no,o.status FROM order_payment_exception x JOIN order_main o ON o.order_no=x.order_no
 WHERE x.status='OPEN' AND o.id>? AND o.order_type IN ('NORMAL','SECKILL') ORDER BY id LIMIT 32`, after, db.Now().Add(-s.Timeout), after)
	if e != nil {
		return after, e
	}
	type work struct {
		id        uint64
		no, state string
	}
	var batch []work
	for rows.Next() {
		var w work
		if e = rows.Scan(&w.id, &w.no, &w.state); e != nil {
			rows.Close()
			return after, e
		}
		batch = append(batch, w)
	}
	if e = rows.Err(); e != nil {
		return after, e
	}
	c()
	var first error
	for _, w := range batch {
		e = nil
		after = w.id
		switch w.state {
		case "PENDING_PAYMENT":
			_, _, e = s.requestClose(ctx, 0, w.no, "", "", "timeout")
		case "CREATING":
			_, e = s.Resume(ctx, w.no, "recovery")
		case "CLOSING":
			e = s.Finish(ctx, w.no, "close")
		}
		if e == nil && w.state != "CLOSING" {
			e = s.Reverse(ctx, w.no)
		}
		if e != nil && first == nil {
			first = &recoveryError{w.no, e}
		}
		if ctx.Err() != nil {
			return after, ctx.Err()
		}
	}
	if len(batch) < 32 {
		after = 0
	}
	return after, first
}

type recoveryError struct {
	no string
	error
}

func (e *recoveryError) Unwrap() error { return e.error }
func (s Closing) Run(ctx context.Context, log interface {
	Log(string, string, map[string]any)
}) {
	var cursor uint64
	for ctx.Err() == nil {
		next, e := s.Scan(ctx, cursor)
		cursor = next
		if e != nil && ctx.Err() == nil {
			fields := map[string]any{"cursor": cursor}
			var r *recoveryError
			if errors.As(e, &r) {
				fields["order_no"] = r.no
			}
			log.Log("warn", "order recovery deferred", fields)
		}
		if next != 0 && e == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
