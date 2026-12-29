package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/api"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
	"time"
)

type PaidConsumer struct {
	db.Store
	Trades pay.TradeReader
}

func (s PaidConsumer) Consume(ctx context.Context, e event.Envelope) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var x pay.Succeeded
	if e.Validate() != nil || e.EventType != "PaymentSucceeded" || e.EventVersion != 1 || e.Producer != "payment" || e.AggregateType != "Payment" || json.Unmarshal(e.Payload, &x) != nil || string(e.AggregateID) != x.Payment || x.Amount == 0 || x.Currency != "CNY" || x.Paid.IsZero() {
		return tasks.Permanent(errors.New("invalid payment event"))
	}
	// Read the immutable winner before opening the Order transaction.
	winner, err := s.Trades.Winner(ctx, x)
	if err != nil {
		return err
	}
	t, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	in, err := inbox.Bind(t, s.Timeout)
	if err != nil {
		return err
	}
	_, err = in.Process(ctx, "order.payment.succeeded.v1", e, func(ctx context.Context) error {
		return s.applyCharge(ctx, t, x, winner, e.EventID, e.TraceID, "")
	})
	if err != nil {
		return err
	}
	return t.Commit()
}

func (s PaidConsumer) applyCharge(ctx context.Context, t *sql.Tx, x pay.Succeeded, winner bool, eventID, trace, held string) error {
	var id, user, amount, used uint64
	var status, currency, res, prior string
	var deadline sql.NullTime
	var why, phase string
	err := t.QueryRowContext(ctx, `SELECT id,user_id,status,payable_amount,currency_code,COALESCE(reservation_no,''),payment_deadline,COALESCE(winning_payment_no,''),COALESCE(close_reason,''),release_phase,points_used FROM order_main WHERE order_no=? AND BINARY order_no=? FOR UPDATE`, x.Order, x.Order).Scan(&id, &user, &status, &amount, &currency, &res, &deadline, &prior, &why, &phase, &used)
	if err != nil {
		return err
	}
	reason := ""
	switch {
	case amount != x.Amount || currency != x.Currency:
		reason = "AMOUNT_MISMATCH"
	case !deadline.Valid || !x.Paid.Before(deadline.Time):
		reason = "LATE_PAYMENT"
	case !winner:
		reason = "NON_WINNER"
	case prior == x.Payment:
		return nil
	case status == "CLOSING" && domain.Recoverable(why, phase, x.Paid.Time, deadline.Time, winner, true):
		// Only the closing orchestrator can supply verified reservation evidence.
		if held == "" {
			return nil
		}
		if held != res {
			return domain.ErrUncertain
		}
	case status != "PENDING_PAYMENT" || res == "":
		reason = "ORDER_STATE"
	}
	if reason != "" {
		r, err := t.ExecContext(ctx, "INSERT INTO order_payment_review(event_id,order_no,payment_no,channel_trade_no,reason) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE event_id=event_id", eventID, x.Order, x.Payment, x.Trade, reason)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n > 1 {
			return errors.New("order review write failed")
		}
		return recordException(ctx, t, x, reason)
	}
	if err = db.One(t.ExecContext(ctx, "UPDATE order_main SET status='PAID',paid_at=?,paid_amount=?,winning_payment_no=?,refund_deadline=?,version=version+1 WHERE id=? AND status=? AND release_phase='NONE' AND winning_payment_no IS NULL", x.Paid.Time, amount, x.Payment, x.Paid.Add(30*24*time.Hour), id, status)); err != nil {
		return err
	}
	if err = db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,trace_id) VALUES(?,?,'PAID','SYSTEM',?)", id, status, trace)); err != nil {
		return err
	}
	if err = db.One(t.ExecContext(ctx, "INSERT INTO order_contribution_fact(kind,source_no,order_no,user_id,amount) VALUES('PAID',?,?,?,?)", x.Order, x.Order, user, amount)); err != nil {
		return err
	}
	if used > 0 {
		if err = s.Enqueue(ctx, t, consumePoints, x.Order, trace, db.Now()); err != nil {
			return err
		}
	}
	body, err := json.Marshal(api.Paid{Order: x.Order, Payment: x.Payment, User: strconv.FormatUint(user, 10), Amount: amount, Currency: currency, At: x.Paid, Reservation: res})
	if err != nil {
		return err
	}
	n, err := db.Number()
	if err != nil {
		return err
	}
	w, err := outbox.Bind(t, s.Timeout)
	if err != nil {
		return err
	}
	return w.Append(ctx, outbox.Record{RoutingKey: "order.paid.v1", Envelope: event.Envelope{EventID: n[:8] + "-" + n[8:12] + "-4" + n[13:16] + "-8" + n[17:20] + "-" + n[20:], EventType: "OrderPaid", EventVersion: 1, Producer: "order", AggregateType: "Order", AggregateID: contract.ID(x.Order), TraceID: trace, OccurredAt: contract.Timestamp{Time: db.Now()}, Payload: body}})
}

func recordException(ctx context.Context, t *sql.Tx, x pay.Succeeded, reason string) error {
	r, e := t.ExecContext(ctx, "INSERT INTO order_payment_exception(order_no,payment_no,channel_trade_no,amount,exception_type) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id", x.Order, x.Payment, x.Trade, x.Amount, reason)
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n > 1 {
		return errors.New("exception write failed")
	}
	return nil
}
