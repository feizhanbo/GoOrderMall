package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"time"
)

// Caller holds the application lock. Amounts and line quantities move together.
func settle(ctx context.Context, t *sql.Tx, no, status, code, trace string, failed time.Time) error {
	var id, amount, done, paid, points uint64
	var deadline time.Time
	e := t.QueryRowContext(ctx, `SELECT o.id,r.refund_amount,o.refunded_amount,o.paid_amount,r.points_returned,o.refund_deadline FROM order_refund r JOIN order_main o ON o.order_no=r.order_no WHERE r.refund_no=? AND o.status='REFUNDING' AND o.refunding_amount=r.refund_amount AND o.winning_payment_no=r.payment_no FOR UPDATE`, no).Scan(&id, &amount, &done, &paid, &points, &deadline)
	if e != nil {
		return e
	}
	if done > paid || amount > paid-done {
		return domain.ErrUncertain
	}
	var until any
	if status == "FAILED" {
		if failed.IsZero() {
			return domain.ErrUncertain
		}
		if end := failed.Add(7 * 24 * time.Hour); end.After(deadline) {
			deadline = end
		}
		until = deadline
	}
	ok := status == "SUCCEEDED"
	if ok {
		done += amount
	}
	next := "PAID"

	var count int
	if e = t.QueryRowContext(ctx, "SELECT COUNT(*) FROM order_refund_item WHERE refund_no=?", no).Scan(&count); e != nil {
		return e
	}
	r, e := t.ExecContext(ctx, `UPDATE order_item i JOIN order_refund_item x ON x.order_item_id=i.id SET i.refunding_qty=0,i.refunded_qty=i.refunded_qty+IF(?,x.quantity,0),x.extension_qty=IF(?,x.quantity,0) WHERE i.order_id=? AND x.refund_no=? AND i.refunding_qty=x.quantity AND i.refunded_qty+x.quantity<=i.quantity`, ok, status == "FAILED", id, no)
	if e != nil {
		return e
	}
	if status == "FAILED" {
		count *= 2
	}
	if n, e := r.RowsAffected(); e != nil || count == 0 || n != int64(count) {
		return domain.ErrUncertain
	}
	var remaining, returned uint64
	if e = t.QueryRowContext(ctx, "SELECT SUM(quantity-refunded_qty),SUM(refunded_qty) FROM order_item WHERE order_id=?", id).Scan(&remaining, &returned); e != nil {
		return e
	}
	if remaining == 0 {
		if done != paid {
			return domain.ErrUncertain
		}
		next = "REFUNDED"
	} else if returned > 0 {
		next = "PARTIALLY_REFUNDED"
	}
	if ok && amount > 0 {
		if e = db.One(t.ExecContext(ctx, "INSERT INTO order_contribution_fact(kind,source_no,order_no,user_id,amount) SELECT 'REFUND',refund_no,order_no,user_id,refund_amount FROM order_refund WHERE refund_no=? AND refund_kind='USER'", no)); e != nil {
			return e
		}
	}
	if ok && points > 0 {
		if e = (db.Store{Timeout: 5 * time.Second}).Enqueue(ctx, t, returnPoints, no, trace, db.Now()); e != nil {
			return e
		}
	}
	if e = db.One(t.ExecContext(ctx, "UPDATE order_main SET status=?,refunded_amount=?,refunding_amount=0,version=version+1 WHERE id=? AND status='REFUNDING'", next, done, id)); e != nil {
		return e
	}
	if e = db.One(t.ExecContext(ctx, "UPDATE order_refund SET status=?,next_sync=NULL,failure_code=NULLIF(?,''),reapply_until=? WHERE refund_no=?", status, code, until, no)); e != nil {
		return e
	}
	return refundLog(ctx, t, id, "REFUNDING", next, trace, no)
}

func (s RefundService) Sync(ctx context.Context, no string) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	r := pay.RefundRequest{No: no}
	var state, kind string
	e := s.DB.QueryRowContext(ctx, "SELECT user_id,order_no,payment_no,refund_amount,COALESCE(reason,''),COALESCE(idempotency_key,''),request_digest,status,refund_kind FROM order_refund WHERE refund_no=?", no).Scan(&r.User, &r.Order, &r.Payment, &r.Amount, &r.Reason, &r.Key, &r.Digest, &state, &kind)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if state == "PENDING" && kind == "USER" {
		if e = s.Payment.CreateRefund(ctx, r); e != nil {
			return e
		}
	}
	fact, e := s.Payment.GetRefund(ctx, no)
	if e != nil {
		return e
	}
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer t.Rollback()
	if e = project(ctx, t, fact, "refund-sync"); e != nil {
		return e
	}
	return t.Commit()
}

func project(ctx context.Context, t *sql.Tx, f pay.RefundResult, trace string) error {
	if f.Currency != "CNY" || f.Amount == 0 {
		return domain.ErrUncertain
	}
	if f.Kind == "SYSTEM" {
		var uid uint64
		e := t.QueryRowContext(ctx, `SELECT o.user_id FROM order_main o JOIN order_payment_exception x ON x.order_no=o.order_no WHERE o.order_no=? AND x.payment_no=? AND x.channel_trade_no=? AND JSON_UNQUOTE(JSON_EXTRACT(x.detail,'$.refund_no'))=? LIMIT 1 FOR UPDATE`, f.Order, f.Payment, f.Trade, f.No).Scan(&uid)
		if e != nil {
			return e
		}
		r, e := t.ExecContext(ctx, `INSERT INTO order_refund(refund_no,user_id,order_no,payment_no,refund_kind,refund_amount,status,created_at,next_sync) VALUES(?,?,?,?,'SYSTEM',?,'PENDING',?,UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE refund_no=refund_no`, f.No, uid, f.Order, f.Payment, f.Amount, f.Created)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n > 1 {
			return domain.ErrUncertain
		}
	}
	var prior string
	e := t.QueryRowContext(ctx, `SELECT status FROM order_refund WHERE refund_no=? AND order_no=? AND payment_no=? AND refund_amount=? AND refund_kind=? FOR UPDATE`, f.No, f.Order, f.Payment, f.Amount, f.Kind).Scan(&prior)
	if e != nil {
		return e
	}
	if prior == "SUCCEEDED" || prior == "REJECTED" || prior == "PENDING_REVIEW" || prior == "FAILED" && f.Kind == "USER" {
		if prior == f.Status {
			return nil
		}
		return domain.ErrUncertain
	}
	terminal := f.Status == "SUCCEEDED" || f.Status == "FAILED"
	if terminal && f.Kind == "USER" {
		return settle(ctx, t, f.No, f.Status, f.Failure, trace, f.Failed)
	}
	if f.Kind == "SYSTEM" {
		status := "REFUND_CREATED"
		if terminal {
			status = "REFUND_" + f.Status
		}
		r, e := t.ExecContext(ctx, "UPDATE order_payment_exception SET status=? WHERE order_no=? AND payment_no=? AND channel_trade_no=? AND JSON_UNQUOTE(JSON_EXTRACT(detail,'$.refund_no'))=?", status, f.Order, f.Payment, f.Trade, f.No)
		if e != nil {
			return e
		}
		if _, e = r.RowsAffected(); e != nil {
			return e
		}
	}
	r, e := t.ExecContext(ctx, `UPDATE order_refund SET status=?,failure_code=NULLIF(?,''),next_sync=IF(?,NULL,DATE_ADD(UTC_TIMESTAMP(3),INTERVAL 5 SECOND)) WHERE refund_no=?`, f.Status, f.Failure, f.Status == "SUCCEEDED", f.No)
	if e != nil {
		return e
	}
	_, e = r.RowsAffected()
	return e
}

func (s RefundService) Consume(ctx context.Context, v event.Envelope) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var x pay.RefundFact
	if v.Validate() != nil || v.EventType != "RefundSucceeded" || v.Producer != "payment" || v.AggregateType != "Refund" || v.EventVersion != 1 || json.Unmarshal(v.Payload, &x) != nil || x.No != string(v.AggregateID) || x.At == nil || x.Amount == 0 {
		return tasks.Permanent(domain.Invalid)
	}
	fact, err := s.Payment.GetRefund(ctx, x.No)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer t.Rollback()
	in, e := inbox.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	_, e = in.Process(ctx, "order.refund.succeeded.v1", v, func(ctx context.Context) error {
		state := "WAITING"
		if err == nil {
			if !matches(x, fact) {
				state = "CONFLICT"
			} else {
				e := project(ctx, t, fact, v.TraceID)
				if e == nil {
					return nil
				}
				if !errors.Is(e, sql.ErrNoRows) {
					return e
				}
			}
		}
		return db.One(t.ExecContext(ctx, "INSERT INTO order_refund_receipt VALUES(?,?,?,?,IF(?='WAITING',UTC_TIMESTAMP(3),NULL))", v.EventID, x.No, v.Payload, state, state))
	})
	if e != nil {
		return e
	}
	return t.Commit()
}
func matches(x pay.RefundFact, f pay.RefundResult) bool {
	return f.Status == "SUCCEEDED" && f.At != nil && x.At != nil && x.At.Equal(f.At.Time) && x.No == f.No && x.Order == f.Order && x.Payment == f.Payment && x.Kind == f.Kind && x.Trade == f.Trade && x.Currency == f.Currency && x.Amount == f.Amount
}

func (s RefundService) Once(ctx context.Context) (bool, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var no, id string
	var raw []byte
	e := s.DB.QueryRowContext(ctx, "SELECT event_id,refund_no,payload FROM order_refund_receipt WHERE next_check_at<=UTC_TIMESTAMP(3) ORDER BY next_check_at LIMIT 1").Scan(&id, &no, &raw)
	if e == nil {
		if e = db.One(s.DB.ExecContext(ctx, "UPDATE order_refund_receipt SET next_check_at=UTC_TIMESTAMP(3)+INTERVAL 30 SECOND WHERE event_id=? AND next_check_at<=UTC_TIMESTAMP(3)", id)); e != nil {
			return false, e
		}
		f, e := s.Payment.GetRefund(ctx, no)
		if e != nil {
			return false, e
		}
		var x pay.RefundFact
		state := "CONFLICT"
		if json.Unmarshal(raw, &x) == nil && matches(x, f) {
			if e = s.Sync(ctx, no); e != nil {
				return false, e
			}
			state = "SETTLED"
		}
		return true, db.One(s.DB.ExecContext(ctx, "UPDATE order_refund_receipt SET status=?,next_check_at=NULL WHERE event_id=? AND status='WAITING'", state, id))
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	e = s.DB.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(x.detail,'$.refund_no')) FROM order_payment_exception x LEFT JOIN order_refund r ON r.refund_no=JSON_UNQUOTE(JSON_EXTRACT(x.detail,'$.refund_no')) WHERE x.status='REFUND_CREATED' AND r.refund_no IS NULL ORDER BY x.updated_at LIMIT 1`).Scan(&no)
	if e == nil {
		return true, s.Sync(ctx, no)
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	e = s.DB.QueryRowContext(ctx, "SELECT refund_no FROM order_refund WHERE next_sync<=UTC_TIMESTAMP(3) ORDER BY next_sync LIMIT 1").Scan(&no)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if e = db.One(s.DB.ExecContext(ctx, "UPDATE order_refund SET next_sync=UTC_TIMESTAMP(3)+INTERVAL 10 SECOND WHERE refund_no=? AND next_sync<=UTC_TIMESTAMP(3)", no)); e != nil {
		return false, e
	}
	return true, s.Sync(ctx, no)
}
