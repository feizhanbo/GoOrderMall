package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
	"time"
)

func (s Store) Winner(ctx context.Context, x api.Succeeded) (bool, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var ok bool
	var amount uint64
	var paid time.Time
	var currency string
	e := s.DB.QueryRowContext(ctx, `SELECT COALESCE(g.winner_trade_id=t.id,0),t.amount,t.paid_at,t.currency_code FROM payment_trade t JOIN payment_gate g ON g.order_no=t.order_no WHERE t.payment_no=? AND t.order_no=? AND t.channel_code='MOCK' AND t.merchant_no=? AND t.environment=? AND t.channel_trade_no=?`, x.Payment, x.Order, domain.Merchant, s.Env, x.Trade).Scan(&ok, &amount, &paid, &currency)
	if e != nil {
		return false, e
	}
	if x.Amount != amount || x.Currency != currency || !x.Paid.Equal(paid) {
		return false, domain.Mismatch
	}
	return ok, nil
}
func (s Store) Callback(ctx context.Context, n domain.Notice) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	raw, e := json.Marshal(n)
	if e != nil {
		return e
	}
	hash := sha256.Sum256(append([]byte("PAYMENT/MOCK/"), raw...))
	var rejected error
	e = s.Within(ctx, func(t *sql.Tx) error {
		reject := func(reason domain.Fault) error {
			rejected = reason
			res, err := t.ExecContext(ctx, "INSERT INTO payment_callback_conflict(fingerprint,reason) VALUES(?,?) ON DUPLICATE KEY UPDATE reason=reason", hash[:], reason)
			if err != nil {
				return err
			}
			if count, err := res.RowsAffected(); err != nil || count > 1 {
				return errors.New("callback conflict storage")
			}
			return nil
		}
		if n.Merchant != domain.Merchant || n.App != domain.App || n.Env != s.Env {
			return reject(domain.Collision)
		}
		var no string
		err := t.QueryRowContext(ctx, "SELECT order_no FROM payment_order WHERE payment_no=? AND BINARY payment_no=?", n.Payment, n.Payment).Scan(&no)
		if errors.Is(err, sql.ErrNoRows) {
			return reject(domain.Missing)
		}
		if err != nil {
			return err
		}
		g, err := lock(ctx, t, no)
		if err != nil {
			return err
		}
		r, err := scan(t.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=? FOR UPDATE", n.Payment))
		if err != nil {
			return err
		}
		if no != n.Order {
			return reject(domain.Collision)
		}
		if r.Amount != n.Amount || r.Currency != n.Currency {
			return reject(domain.Mismatch)
		}
		var old []byte
		err = t.QueryRowContext(ctx, "SELECT callback_fingerprint FROM payment_callback_log WHERE channel_code='MOCK' AND channel_event_id=?", n.Event).Scan(&old)
		if err == nil {
			if !bytes.Equal(old, hash[:]) {
				return reject(domain.Collision)
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var exists bool
		if n.Status == "SUCCEEDED" {
			var pay string
			var at time.Time
			err = t.QueryRowContext(ctx, "SELECT payment_no,paid_at FROM payment_trade WHERE channel_code='MOCK' AND merchant_no=? AND environment=? AND channel_trade_no=?", n.Merchant, n.Env, n.Trade).Scan(&pay, &at)
			exists = err == nil
			if exists && (pay != n.Payment || !at.Equal(n.At.Time)) {
				return reject(domain.Collision)
			}
			if !exists && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		// Keep only the status and a canonical digest, never the signed body.
		err = One(t.ExecContext(ctx, `INSERT INTO payment_callback_log(channel_code,channel_event_id,callback_fingerprint,payment_no,callback_kind,channel_trade_no,signature_verified,process_status,payload,processed_at)
 VALUES('MOCK',?,?,?,'PAYMENT',?,1,'PROCESSED',JSON_OBJECT('status',?),UTC_TIMESTAMP(3))`, n.Event, hash[:], n.Payment, n.Trade, n.Status))
		var dup *mysql.MySQLError
		if errors.As(err, &dup) && dup.Number == 1062 {
			return reject(domain.Collision)
		}
		if err != nil {
			return err
		}
		if n.Status == "SUCCEEDED" && !exists {
			f := domain.Fact{Status: n.Status, Trades: []string{n.Trade}, At: n.At.Time}
			if err = s.trades(ctx, t, r, f); err != nil {
				return err
			}
		}
		if n.Status == "SUCCEEDED" && (r.Status == "CLOSED" || r.Status == "FAILED") {
			// Preserve the independent debit and its event without reopening the attempt.
			return One(t.ExecContext(ctx, "UPDATE payment_callback_log SET process_status='LATE_SUCCESS' WHERE channel_code='MOCK' AND channel_event_id=?", n.Event))
		}
		if domain.Terminal(r.Status) || r.Status == n.Status || g.active != r.No {
			return nil
		}
		switch n.Status {
		case "SUCCEEDED":
			err = One(t.ExecContext(ctx, "UPDATE payment_order SET status='SUCCEEDED',paid_amount=amount,paid_at=?,channel_trade_no=?,next_check_at=NULL,check_token=NULL,check_until=NULL WHERE id=?", n.At.Time, n.Trade, r.ID))
		case "FAILED":
			if err = One(t.ExecContext(ctx, "UPDATE payment_gate SET active_payment_no=NULL WHERE order_no=? AND active_payment_no=?", no, r.No)); err != nil {
				return err
			}
			err = One(t.ExecContext(ctx, "UPDATE payment_order SET status='FAILED',next_check_at=NULL,check_token=NULL,check_until=NULL WHERE id=?", r.ID))
		case "PROCESSING":
			if r.Status != "INIT" {
				return nil
			}
			err = One(t.ExecContext(ctx, "UPDATE payment_order SET status='PROCESSING' WHERE id=?", r.ID))
		default:
			return domain.Invalid
		}
		if err != nil {
			return err
		}
		return One(t.ExecContext(ctx, "UPDATE payment_attempt SET status=? WHERE payment_id=? AND status=?", n.Status, r.ID, r.Status))
	})
	if e != nil {
		return e
	}
	return rejected
}
