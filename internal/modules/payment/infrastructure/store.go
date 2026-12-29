package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/shared/contract"
	"time"
)

type Store struct {
	RefundLog interface {
		Log(string, string, map[string]any)
	}
	DB      *sql.DB
	Timeout time.Duration
	Env     string
}

func (s Store) Check(ctx context.Context) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	for _, q := range []string{readSQL, "SELECT source_trade_id,active_request FROM payment_refund", "SELECT attempt_no FROM refund_attempt", "SELECT request_no FROM payment_mock_refund", "SELECT notice FROM payment_refund_delivery", "SELECT action FROM payment_refund_operation", "SELECT callback_fingerprint FROM payment_callback_log", "SELECT reason FROM payment_callback_conflict", "SELECT operation_no FROM payment_mock_delivery", "SELECT request_digest FROM payment_key", "SELECT channel_trade_no FROM payment_trade", "SELECT scenario FROM payment_mock_channel", "SELECT request_digest FROM payment_mock_operation", "SELECT manual_at,check_until FROM payment_order"} {
		rows, e := s.DB.QueryContext(ctx, q+" LIMIT 0")
		if e != nil {
			return e
		}
		if e = rows.Close(); e != nil {
			return e
		}
	}
	return nil
}
func One(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("unexpected payment row count")
	}
	return nil
}
func (s Store) Within(ctx context.Context, fn func(*sql.Tx) error) error {
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return e
	}
	defer t.Rollback()
	if e = fn(t); e != nil {
		return e
	}
	return t.Commit()
}

type gate struct {
	closing, winner bool
	active          string
}

func lock(ctx context.Context, t *sql.Tx, no string) (gate, error) {
	var g gate
	r, e := t.ExecContext(ctx, "INSERT INTO payment_gate(order_no) VALUES(?) ON DUPLICATE KEY UPDATE version=version+1", no)
	if e != nil {
		return g, e
	}
	if n, e := r.RowsAffected(); e != nil || n < 1 || n > 2 {
		return g, errors.New("payment gate not acquired")
	}
	e = t.QueryRowContext(ctx, "SELECT closing,winner_trade_id IS NOT NULL,COALESCE(active_payment_no,'') FROM payment_gate WHERE order_no=? FOR UPDATE", no).Scan(&g.closing, &g.winner, &g.active)
	return g, e
}

const readSQL = `SELECT p.id,p.user_id,p.payment_no,p.order_no,p.status,p.amount,p.currency_code,p.expire_at,a.channel_request_no,g.closing,COALESCE(p.check_token,'')
 FROM payment_order p JOIN payment_attempt a ON a.payment_id=p.id JOIN payment_gate g ON g.order_no=p.order_no`

func scan(row interface{ Scan(...any) error }) (domain.Record, error) {
	var r domain.Record
	e := row.Scan(&r.ID, &r.User, &r.No, &r.Order, &r.Status, &r.Amount, &r.Currency, &r.Expires.Time, &r.Request, &r.Closing, &r.Token)
	if errors.Is(e, sql.ErrNoRows) {
		e = domain.Missing
	}
	return r, e
}
func (s Store) Read(ctx context.Context, uid uint64, no string) (domain.Record, error) {
	return scan(s.DB.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=? AND BINARY p.payment_no=? AND p.user_id=?", no, no, uid))
}
func (s Store) Page(ctx context.Context, uid uint64, no string, page, size uint64) (contract.Page[api.Payment], error) {
	p := contract.Page[api.Payment]{Items: []api.Payment{}, Page: page, PageSize: size}
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return p, e
	}
	defer t.Rollback()
	if e = t.QueryRowContext(ctx, "SELECT COUNT(*) FROM payment_order WHERE user_id=? AND order_no=?", uid, no).Scan(&p.Total); e != nil {
		return p, e
	}
	rows, e := t.QueryContext(ctx, readSQL+" WHERE p.user_id=? AND p.order_no=? ORDER BY p.created_at DESC,p.id DESC LIMIT ? OFFSET ?", uid, no, size, (page-1)*size)
	if e != nil {
		return p, e
	}
	defer rows.Close()
	for rows.Next() {
		r, e := scan(rows)
		if e != nil {
			return p, e
		}
		p.Items = append(p.Items, r.View())
	}
	return p, rows.Err()
}

// Register serializes all keys for the order. Only the inserting caller sends Create.
func (s Store) Register(ctx context.Context, o order.Payable, key string) (r domain.Record, fresh bool, err error) {
	digest := sha256.Sum256([]byte(`{"body":{"channel":"MOCK","payment_method":"TEST"},"path":"/api/v1/orders/` + o.No + `/payments"}`))
	err = s.Within(ctx, func(t *sql.Tx) error {
		g, e := lock(ctx, t, o.No)
		if e != nil {
			return e
		}
		var old []byte
		var no string
		e = t.QueryRowContext(ctx, "SELECT payment_no,request_digest FROM payment_key WHERE user_id=? AND order_no=? AND idempotency_key=?", o.UserID, o.No, key).Scan(&no, &old)
		if e == nil {
			if !bytes.Equal(old, digest[:]) {
				return domain.Reused
			}
			r, e = scan(t.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=?", no))
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if o.Status != "PENDING_PAYMENT" || o.Amount == 0 || o.Currency != "CNY" || !domain.Now().Before(o.Deadline) || g.closing || g.winner {
			return domain.Conflict
		}
		no = g.active
		if no == "" {
			no, e = domain.Number()
			if e != nil {
				return e
			}
			request, e := domain.Number()
			if e != nil {
				return e
			}
			res, e := t.ExecContext(ctx, `INSERT INTO payment_order(payment_no,request_digest,order_id,order_no,user_id,amount,channel_code,idempotency_key,expire_at,next_check_at) VALUES(?,?,?,?,?,?,'MOCK',?,?,?)`, no, digest[:], o.ID, o.No, o.UserID, o.Amount, key, o.Deadline, domain.Now().Add(s.Timeout))
			if e = One(res, e); e != nil {
				return e
			}
			id, e := res.LastInsertId()
			if e != nil {
				return e
			}
			if e = One(t.ExecContext(ctx, "INSERT INTO payment_attempt(payment_id,attempt_no,channel_code,channel_request_no,status) VALUES(?,?,'MOCK',?,'INIT')", id, no, request)); e != nil {
				return e
			}
			if e = One(t.ExecContext(ctx, "UPDATE payment_gate SET active_payment_no=? WHERE order_no=?", no, o.No)); e != nil {
				return e
			}
			fresh = true
		}
		r, e = scan(t.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=?", no))
		if e != nil {
			return e
		}
		if r.Amount != o.Amount || r.User != o.UserID || r.Currency != o.Currency || !r.Expires.Equal(o.Deadline) {
			return domain.Conflict
		}
		return One(t.ExecContext(ctx, "INSERT INTO payment_key(user_id,order_no,idempotency_key,request_digest,payment_no) VALUES(?,?,?,?,?)", o.UserID, o.No, key, digest[:], no))
	})
	return
}
func (s Store) Seal(ctx context.Context, no string) (r domain.Record, e error) {
	e = s.Within(ctx, func(t *sql.Tx) error {
		g, err := lock(ctx, t, no)
		if err != nil {
			return err
		}
		if !g.closing {
			if err = One(t.ExecContext(ctx, "UPDATE payment_gate SET closing=1 WHERE order_no=?", no)); err != nil {
				return err
			}
		}
		if g.active == "" {
			r.Order = no
			r.Status = "CLOSED"
			return nil
		}
		r, err = scan(t.QueryRowContext(ctx, readSQL+" WHERE p.payment_no=?", g.active))
		r.Closing = g.closing // prior gate state for the close orchestrator
		return err
	})
	return
}
