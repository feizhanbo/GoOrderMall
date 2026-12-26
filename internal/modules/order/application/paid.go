package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/api"
	db "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/outbox"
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
		return errors.New("invalid payment event")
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
		var id, user, amount uint64
		var status, currency, res, prior string
		var deadline sql.NullTime
		err := t.QueryRowContext(ctx, `SELECT id,user_id,status,payable_amount,currency_code,COALESCE(reservation_no,''),payment_deadline,COALESCE(winning_payment_no,'') FROM order_main WHERE order_no=? AND BINARY order_no=? FOR UPDATE`, x.Order, x.Order).Scan(&id, &user, &status, &amount, &currency, &res, &deadline, &prior)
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
		case status != "PENDING_PAYMENT" || res == "":
			reason = "ORDER_STATE"
		}
		if reason != "" {
			r, err := t.ExecContext(ctx, "INSERT INTO order_payment_review(event_id,order_no,payment_no,channel_trade_no,reason) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE event_id=event_id", e.EventID, x.Order, x.Payment, x.Trade, reason)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n > 1 {
				return errors.New("order review write failed")
			}
			return nil
		}
		if err = db.One(t.ExecContext(ctx, "UPDATE order_main SET status='PAID',paid_at=?,paid_amount=?,winning_payment_no=?,refund_deadline=?,version=version+1 WHERE id=? AND status='PENDING_PAYMENT' AND winning_payment_no IS NULL", x.Paid.Time, amount, x.Payment, x.Paid.Add(30*24*time.Hour), id)); err != nil {
			return err
		}
		if err = db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,trace_id) VALUES(?,'PENDING_PAYMENT','PAID','SYSTEM',?)", id, e.TraceID)); err != nil {
			return err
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
		return w.Append(ctx, outbox.Record{RoutingKey: "order.paid.v1", Envelope: event.Envelope{EventID: n[:8] + "-" + n[8:12] + "-4" + n[13:16] + "-8" + n[17:20] + "-" + n[20:], EventType: "OrderPaid", EventVersion: 1, Producer: "order", AggregateType: "Order", AggregateID: contract.ID(x.Order), TraceID: e.TraceID, OccurredAt: contract.Timestamp{Time: db.Now()}, Payload: body}})
	})
	if err != nil {
		return err
	}
	return t.Commit()
}
