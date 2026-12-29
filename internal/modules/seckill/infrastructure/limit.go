package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/modules/seckill/domain"
)

type Store struct{ DB *sql.DB }

// Tx belongs solely to Seckill. Admission can bind its own local transaction.
type Tx struct {
	*sql.Tx
	Ctx context.Context
}

func (s Store) Within(ctx context.Context, read bool, fn func(Tx) error) error {
	level := sql.LevelReadCommitted
	if read {
		level = sql.LevelRepeatableRead
	}
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: level, ReadOnly: read})
	if e != nil {
		return fmt.Errorf("begin seckill: %w", e)
	}
	defer tx.Rollback()
	if e = fn(Tx{tx, ctx}); e != nil {
		return fmt.Errorf("seckill transaction: %w", e)
	}
	if e = tx.Commit(); e != nil {
		return fmt.Errorf("commit seckill: %w", e)
	}
	return nil
}
func (t Tx) exec(q string, args ...any) (int64, error) {
	r, e := t.ExecContext(t.Ctx, q, args...)
	if e != nil {
		var m *mysql.MySQLError
		if errors.As(e, &m) && m.Number == 1062 {
			return 0, api.ErrConflict
		}
		return 0, e
	}
	return r.RowsAffected()
}
func (t Tx) Operation(no string, lock bool) (api.Operation, error) {
	var v api.Operation
	q := `SELECT request_no,session_id,sku_id,user_id,quantity,COALESCE(order_no,''),status,version FROM seckill_limit_operation WHERE request_no=?`
	if lock {
		q += " FOR UPDATE"
	}
	e := t.QueryRowContext(t.Ctx, q, no).Scan(&v.RequestNo, &v.SessionID, &v.SKU, &v.UserID, &v.Quantity, &v.OrderNo, &v.Status, &v.Version)
	if errors.Is(e, sql.ErrNoRows) {
		return v, api.ErrMissing
	}
	if e != nil {
		return v, e
	}
	b, e := t.Balance(v.LimitKey, lock)
	v.Limit = b.Limit
	return v, e
}
func (t Tx) Balance(k api.LimitKey, lock bool) (api.Balance, error) {
	var b api.Balance
	q := "SELECT limit_qty,reserved_qty,purchased_qty FROM seckill_user_quota WHERE session_id=? AND sku_id=? AND user_id=?"
	if lock {
		q += " FOR UPDATE"
	}
	e := t.QueryRowContext(t.Ctx, q, k.SessionID, k.SKU, k.UserID).Scan(&b.Limit, &b.Reserved, &b.Purchased)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	return b, e
}
func (t Tx) move(h api.Hold, status string) error {
	b, e := t.Balance(h.LimitKey, true)
	if e != nil {
		return e
	}
	if b.Limit != h.Limit {
		return api.ErrConflict
	}
	next, e := domain.Apply(b, h.Quantity, status)
	if e != nil {
		return e
	}
	n, e := t.exec(`UPDATE seckill_user_quota SET reserved_qty=?,purchased_qty=? WHERE session_id=? AND sku_id=? AND user_id=? AND limit_qty=? AND reserved_qty=? AND purchased_qty=?`, next.Reserved, next.Purchased, h.SessionID, h.SKU, h.UserID, b.Limit, b.Reserved, b.Purchased)
	if e != nil {
		return e
	}
	if n != 1 {
		return api.ErrConflict
	}
	return nil
}
func (t Tx) Hold(h api.Hold) (api.Operation, error) {
	var v api.Operation
	if err := domain.Validate(h); err != nil {
		return v, err
	}
	raw, e := json.Marshal(h)
	if e != nil {
		return v, e
	}
	d := sha256.Sum256(raw)
	n, e := t.exec(`INSERT INTO seckill_limit_operation(request_no,session_id,sku_id,user_id,quantity,request_digest,status) VALUES(?,?,?,?,?,?,'HELD')`, h.RequestNo, h.SessionID, h.SKU, h.UserID, h.Quantity, d[:])
	if e != nil && !errors.Is(e, api.ErrConflict) {
		return v, e
	}
	if errors.Is(e, api.ErrConflict) {
		var old []byte
		if e = t.QueryRowContext(t.Ctx, "SELECT request_digest FROM seckill_limit_operation WHERE request_no=?", h.RequestNo).Scan(&old); e != nil {
			return v, e
		}
		if !bytes.Equal(old, d[:]) {
			return v, api.ErrConflict
		}
		return t.Operation(h.RequestNo, false)
	}
	if n != 1 {
		return v, api.ErrConflict
	}
	n, e = t.exec(`INSERT INTO seckill_user_quota(session_id,sku_id,user_id,limit_qty) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE id=id`, h.SessionID, h.SKU, h.UserID, h.Limit)
	if e != nil {
		return v, e
	}
	if n != 0 && n != 1 {
		return v, api.ErrConflict
	}
	if e = t.move(h, api.Held); e != nil {
		return v, e
	}
	return api.Operation{Hold: h, Status: api.Held, Version: 1}, nil
}
func (t Tx) Finish(no, order, state string) (api.Operation, error) {
	v, e := t.Operation(no, true)
	if e != nil {
		return v, e
	}
	if v.Status != api.Held {
		if v.Status != state {
			return v, api.ErrTerminal
		}
		if v.OrderNo != order {
			return v, api.ErrConflict
		}
		return v, nil
	}
	if e = t.move(v.Hold, state); e != nil {
		return v, e
	}
	n, e := t.exec("UPDATE seckill_limit_operation SET order_no=NULLIF(?,''),status=?,version=version+1 WHERE request_no=? AND status='HELD' AND version=?", order, state, no, v.Version)
	if e != nil {
		return v, e
	}
	if n != 1 {
		return v, api.ErrConflict
	}
	v.Status = state
	v.OrderNo = order
	v.Version++
	return v, nil
}
