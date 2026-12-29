package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/shared/contract"
	"time"
)

func (s Store) CreateRefund(ctx context.Context, r api.RefundRequest) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	return s.Within(ctx, func(t *sql.Tx) error {
		var trade, pid, oid, paid uint64
		e := t.QueryRowContext(ctx, `SELECT x.id,p.id,p.order_id,x.amount FROM payment_trade x JOIN payment_gate g ON g.winner_trade_id=x.id AND x.order_no=g.order_no JOIN payment_order p ON p.payment_no=x.payment_no WHERE x.payment_no=? AND x.order_no=? AND p.user_id=? AND x.environment=? AND x.currency_code='CNY' AND p.status='SUCCEEDED' FOR UPDATE`, r.Payment, r.Order, r.User, s.Env).Scan(&trade, &pid, &oid, &paid)
		if e != nil {
			return e
		}
		var old []byte
		var amount uint64
		e = t.QueryRowContext(ctx, "SELECT request_digest,refund_amount FROM payment_refund WHERE source_trade_id=? AND refund_no=? AND refund_kind='USER' AND idempotency_key=?", trade, r.No, r.Key).Scan(&old, &amount)
		if e == nil {
			if !bytes.Equal(old, r.Digest) || amount != r.Amount {
				return domain.Reused
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e = t.QueryRowContext(ctx, "SELECT COALESCE(SUM(refund_amount),0) FROM payment_refund WHERE source_trade_id=? AND status NOT IN ('FAILED','REJECTED')", trade).Scan(&amount); e != nil {
			return e
		}
		if r.Amount == 0 || amount > paid || r.Amount > paid-amount {
			return domain.Conflict
		}
		return One(t.ExecContext(ctx, `INSERT INTO payment_refund(refund_no,user_id,refund_kind,request_digest,source_trade_id,payment_id,order_id,order_no,refund_amount,idempotency_key,reason) VALUES(?,?,'USER',?,?,?,?,?,?,?,?)`, r.No, r.User, r.Digest, trade, pid, oid, r.Order, r.Amount, r.Key, r.Reason))
	})
}

const refundRead = `SELECT r.refund_no,r.order_no,r.refund_kind,x.payment_no,x.channel_trade_no,r.refund_amount,r.currency_code,r.status,r.created_at,COALESCE(r.failure_code,''),r.failed_at,r.succeeded_at,COALESCE(r.active_request,''),r.auto_retries,r.accepted_at,r.unknown_since,r.manual_at,COALESCE(r.check_token,'') FROM payment_refund r JOIN payment_trade x ON x.id=r.source_trade_id WHERE r.refund_no=? AND BINARY r.refund_no=? AND x.environment=?`

type refund struct {
	api.RefundResult
	Request, Token            string
	Retries                   int
	Accepted, Unknown, Manual sql.NullTime
}

func scanRefund(row *sql.Row) (refund, error) {
	var r refund
	var failed, at sql.NullTime
	e := row.Scan(&r.No, &r.Order, &r.Kind, &r.Payment, &r.Trade, &r.Amount, &r.Currency, &r.Status, &r.Created, &r.Failure, &failed, &at, &r.Request, &r.Retries, &r.Accepted, &r.Unknown, &r.Manual, &r.Token)
	r.Failed = failed.Time
	if at.Valid {
		r.At = &contract.Timestamp{Time: at.Time}
	}
	return r, e
}
func (s Store) GetRefund(ctx context.Context, no string) (api.RefundResult, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	r, e := scanRefund(s.DB.QueryRowContext(ctx, refundRead, no, no, s.Env))
	return r.RefundResult, e
}
func (s Store) lockedRefund(ctx context.Context, t *sql.Tx, no string) (refund, error) {
	return scanRefund(t.QueryRowContext(ctx, refundRead+" FOR UPDATE", no, no, s.Env))
}
func (s Store) attempt(ctx context.Context, t *sql.Tx, r *refund, kind string) error {
	no, e := domain.Number()
	if e != nil {
		return e
	}
	digest := sha256.Sum256([]byte(r.No + "/" + no))
	if e = One(t.ExecContext(ctx, `INSERT INTO refund_attempt(attempt_no,channel_code,channel_request_no,refund_no,attempt_kind,status,request_digest) VALUES(?,'MOCK',?,?,?,'INIT',?)`, no, no, r.No, kind, digest[:])); e != nil {
		return e
	}
	r.Request = no
	return One(t.ExecContext(ctx, `UPDATE payment_refund SET active_request=?,status='PROCESSING',manual_at=NULL,unknown_since=NULL,accepted_at=NULL,failed_at=NULL,failure_code=NULL,check_token=NULL,next_check_at=UTC_TIMESTAMP(3) WHERE refund_no=? AND status IN ('PENDING','FAILED')`, no, r.No))
}

type RefundProvider interface {
	Lookup(context.Context, string) (domain.RefundOutcome, error)
	Dispatch(context.Context, string, string, uint64) (domain.RefundOutcome, error)
}
type RefundWorker struct {
	Store
	Provider RefundProvider
	Log      interface {
		Log(string, string, map[string]any)
	}
}

func (w RefundWorker) Once(ctx context.Context) (bool, error) {
	ctx, c := context.WithTimeout(ctx, w.Timeout)
	defer c()
	token, e := domain.Number()
	if e != nil {
		return false, e
	}
	var r refund
	var attemptState string
	e = w.Within(ctx, func(t *sql.Tx) error {
		var no string
		e := t.QueryRowContext(ctx, `SELECT refund_no FROM payment_refund WHERE status IN ('PROCESSING','UNKNOWN','PENDING') AND (next_check_at IS NULL OR next_check_at<=UTC_TIMESTAMP(3)) ORDER BY next_check_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&no)
		if e != nil {
			return e
		}
		r, e = w.lockedRefund(ctx, t, no)
		if e != nil {
			return e
		}
		if r.Status == "PENDING" {
			kind := "INITIAL"
			if r.Retries > 0 {
				kind = "AUTO"
			}
			if e = w.attempt(ctx, t, &r, kind); e != nil {
				return e
			}
		}
		if e = t.QueryRowContext(ctx, "SELECT status FROM refund_attempt WHERE attempt_no=? AND refund_no=?", r.Request, no).Scan(&attemptState); e != nil {
			return e
		}
		return One(t.ExecContext(ctx, "UPDATE payment_refund SET check_token=?,next_check_at=? WHERE refund_no=?", token, domain.Now().Add(w.Timeout), no))
	})
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	call, stop := context.WithTimeout(ctx, w.Timeout/2)
	defer stop()
	x, e := w.Provider.Lookup(call, r.Request)
	if errors.Is(e, domain.Missing) && attemptState == "INIT" {
		x, e = w.Provider.Dispatch(call, r.Request, r.No, r.Amount)
	}
	if e != nil {
		x = domain.RefundOutcome{Status: "UNKNOWN"}
	}
	var alert bool
	e = w.Within(ctx, func(t *sql.Tx) error {
		current, e := w.lockedRefund(ctx, t, r.No)
		if e != nil {
			return e
		}
		if current.Token != token || current.Request != r.Request {
			return nil
		}
		alert, e = w.applyRefund(ctx, t, current, x)
		return e
	})
	if e == nil && alert && w.Log != nil {
		w.Log.Log("error", "refund requires manual investigation", map[string]any{"refund_no": r.No, "order_no": r.Order})
	}
	return true, e
}

func (s Store) applyRefund(ctx context.Context, t *sql.Tx, r refund, x domain.RefundOutcome) (bool, error) {
	if r.Status != "PROCESSING" && r.Status != "UNKNOWN" {
		return false, nil
	}
	if x.Status != "UNKNOWN" && (x.Amount != r.Amount || x.No != r.No || x.Request != r.Request || x.At.IsZero()) {
		return false, domain.Mismatch
	}
	now := domain.Now()
	var code, failed, success, next any
	state := x.Status
	manual := r.Manual
	switch x.Status {
	case "SUCCEEDED":
		success = x.At
		r.At = &contract.Timestamp{Time: x.At}
		if e := s.Emit(ctx, t, "RefundSucceeded", "refund.succeeded.v1", "Refund", r.No, "", r.RefundFact); e != nil {
			return false, e
		}
	case "FAILED":
		failed = now
		code = "CHANNEL_FAILED"
		if r.Kind == "SYSTEM" {
			var kind string
			if e := t.QueryRowContext(ctx, "SELECT attempt_kind FROM refund_attempt WHERE attempt_no=?", r.Request).Scan(&kind); e != nil {
				return false, e
			}
			delay := domain.RefundRetry(r.Retries)
			if kind != "MANUAL" && x.Retryable && delay > 0 {
				state = "PENDING"
				next = now.Add(delay)
				r.Retries++
			} else {
				manual = sql.NullTime{Time: now, Valid: true}
			}
		}
	case "PROCESSING":
		if !r.Accepted.Valid {
			r.Accepted = sql.NullTime{Time: x.At, Valid: true}
		}
		next = now.Add(5 * time.Minute)
		if !now.Before(r.Accepted.Time.Add(24 * time.Hour)) {
			manual = sql.NullTime{Time: now, Valid: true}
			next = now.Add(30 * time.Minute)
		}
	case "UNKNOWN":
		if !r.Unknown.Valid {
			r.Unknown = sql.NullTime{Time: now, Valid: true}
			next = now
		} else {
			next = domain.Next(r.Unknown.Time, now)
		}
		if !now.Before(r.Unknown.Time.Add(30 * time.Minute)) {
			manual = sql.NullTime{Time: now, Valid: true}
		}
	default:
		return false, domain.Invalid
	}
	if r.Manual.Valid {
		manual = r.Manual
	}
	res, e := t.ExecContext(ctx, "UPDATE refund_attempt SET status=?,error_code=? WHERE attempt_no=? AND status IN ('INIT','UNKNOWN','PROCESSING')", x.Status, code, r.Request)
	if e != nil {
		return false, e
	}
	if n, e := res.RowsAffected(); e != nil || n > 1 || n == 0 && domain.Terminal(x.Status) {
		return false, domain.Conflict
	}
	e = One(t.ExecContext(ctx, `UPDATE payment_refund SET status=?,failure_code=?,failed_at=?,succeeded_at=?,channel_refund_no=?,next_check_at=?,unknown_since=?,accepted_at=?,manual_at=?,auto_retries=?,check_token=NULL WHERE refund_no=? AND active_request=?`, state, code, failed, success, r.Request, next, r.Unknown, r.Accepted, manual, r.Retries, r.No, r.Request))
	return !r.Manual.Valid && manual.Valid, e
}

func (s Store) RefundCallback(ctx context.Context, n domain.Notice) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	raw, e := json.Marshal(n)
	if e != nil {
		return e
	}
	h := sha256.Sum256(append([]byte("REFUND/MOCK/"), raw...))
	var bad error
	var alert bool
	e = s.Within(ctx, func(t *sql.Tx) error {
		reject := func(reason domain.Fault) error {
			bad = reason
			res, e := t.ExecContext(ctx, "INSERT INTO payment_callback_conflict(fingerprint,reason) VALUES(?,?) ON DUPLICATE KEY UPDATE reason=reason", h[:], reason)
			if e != nil {
				return e
			}
			_, e = res.RowsAffected()
			return e
		}
		r, e := s.lockedRefund(ctx, t, n.Refund)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.Missing
		}
		if e != nil {
			return e
		}
		if n.Env != s.Env || n.Merchant != domain.Merchant || n.App != domain.App || n.Trade != r.Trade || n.Order != r.Order || n.Payment != r.Payment {
			return reject(domain.Collision)
		}
		if n.Amount != r.Amount || n.Currency != "CNY" {
			return reject(domain.Mismatch)
		}
		var prior []byte
		e = t.QueryRowContext(ctx, "SELECT callback_fingerprint FROM payment_callback_log WHERE channel_code='MOCK' AND channel_event_id=?", n.Event).Scan(&prior)
		if e == nil {
			if !bytes.Equal(prior, h[:]) {
				return reject(domain.Collision)
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var old string
		e = t.QueryRowContext(ctx, "SELECT status FROM refund_attempt WHERE attempt_no=? AND refund_no=?", n.ChannelRefund, r.No).Scan(&old)
		if errors.Is(e, sql.ErrNoRows) {
			return reject(domain.Collision)
		}
		if e != nil {
			return e
		}
		if old == "SUCCEEDED" && n.Status == "SUCCEEDED" && (r.At == nil || !r.At.Equal(n.At.Time)) {
			return reject(domain.Collision)
		}
		if domain.Terminal(old) && domain.Terminal(n.Status) && old != n.Status {
			return reject(domain.Collision)
		}
		if e = One(t.ExecContext(ctx, `INSERT INTO payment_callback_log(channel_code,channel_event_id,callback_fingerprint,payment_no,callback_kind,refund_no,channel_trade_no,signature_verified,process_status,payload,processed_at) VALUES('MOCK',?,?,?,'REFUND',?,?,1,'PROCESSED',JSON_OBJECT('status',?,'request_no',?),UTC_TIMESTAMP(3))`, n.Event, h[:], n.Payment, r.No, r.Trade, n.Status, n.ChannelRefund)); e != nil {
			return e
		}
		if n.ChannelRefund != r.Request || domain.Terminal(old) || n.Status == "PROCESSING" && old == "PROCESSING" {
			return nil
		}
		alert, e = s.applyRefund(ctx, t, r, domain.RefundOutcome{No: r.No, Amount: r.Amount, Request: r.Request, Status: n.Status, At: n.At.Time, Retryable: true})
		return e
	})
	if e != nil {
		return e
	}
	if alert && s.RefundLog != nil {
		s.RefundLog.Log("error", "refund requires manual investigation", map[string]any{"refund_no": n.Refund, "order_no": n.Order, "channel_event_id": n.Event})
	}
	return bad
}
