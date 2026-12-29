package infrastructure

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"math"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
	"time"
)

type Store struct{ DB *sql.DB }
type Tx struct {
	*sql.Tx
	Ctx context.Context
}

func UUID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func (s Store) Check(ctx context.Context) error {
	for _, q := range []string{
		"SELECT total_stock,available_stock,reserved_stock,sold_stock,seckill_locked_stock,version FROM inventory_stock LIMIT 0",
		"SELECT request_digest,reservation_no,seckill_request_no FROM inventory_reservation LIMIT 0",
		"SELECT quantity FROM inventory_reservation_item LIMIT 0",
		"SELECT total_after,locked_after,sold_after FROM inventory_ledger LIMIT 0",
		"SELECT id,request_digest FROM inventory_adjustment LIMIT 0",
		"SELECT delta FROM inventory_adjustment_item LIMIT 0",
		"SELECT event_id FROM outbox_events LIMIT 0"} {
		r, e := s.DB.QueryContext(ctx, q)
		if e != nil {
			return fmt.Errorf("inventory schema: %w", e)
		}
		if e = r.Close(); e != nil {
			return e
		}
	}
	return nil
}
func mysqlCode(e error, n uint16) bool {
	var m *mysql.MySQLError
	return errors.As(e, &m) && m.Number == n
}

var initRace = errors.New("concurrent inventory initialization")

// Retry only rolled-back transactions. Never retry an uncertain COMMIT.
func (s Store) Within(ctx context.Context, read bool, fn func(Tx) error) error {
	opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	if read {
		opts.Isolation = sql.LevelRepeatableRead
		opts.ReadOnly = true
	}
	for attempt := 0; ; attempt++ {
		tx, e := s.DB.BeginTx(ctx, opts)
		if e != nil {
			return fmt.Errorf("begin inventory: %w", e)
		}
		e = func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					_ = tx.Rollback()
					panic(r)
				}
			}()
			return fn(Tx{tx, ctx})
		}()
		if e == nil {
			if e = tx.Commit(); e != nil {
				return fmt.Errorf("commit inventory: %w", e)
			}
			return nil
		}
		rb := tx.Rollback()
		if rb != nil && !errors.Is(rb, sql.ErrTxDone) {
			return errors.Join(e, rb)
		}
		if attempt >= 3 || !(mysqlCode(e, 1213) || errors.Is(e, initRace)) {
			return fmt.Errorf("inventory transaction: %w", e)
		}
	}
}
func one(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return fmt.Errorf("expected one inventory row, got %d", n)
	}
	return nil
}
func (t Tx) exec(q string, args ...any) error { return one(t.ExecContext(t.Ctx, q, args...)) }
func (t Tx) Adjustment(a api.Adjustment, uid uint64, digest []byte) (uint64, bool, error) {
	r, e := t.ExecContext(t.Ctx, "INSERT INTO inventory_adjustment(adjustment_no,operator_id,reason,request_digest) VALUES(?,?,?,?)", a.No, uid, a.Reason, digest)
	if mysqlCode(e, 1062) {
		var old []byte
		e = t.QueryRowContext(t.Ctx, "SELECT request_digest FROM inventory_adjustment WHERE adjustment_no=?", a.No).Scan(&old)
		if e == nil && !bytes.Equal(old, digest) {
			e = api.ErrConflict
		}
		return 0, false, e
	}
	if e = one(r, e); e != nil {
		return 0, false, e
	}
	id, e := r.LastInsertId()
	return uint64(id), true, e
}
func (t Tx) AddChange(no string, c api.Change) error {
	return t.exec("INSERT INTO inventory_adjustment_item(adjustment_no,warehouse_code,sku_id,delta) VALUES(?,?,?,?)", no, c.Warehouse, c.SKU, c.Delta)
}

const stockFields = "sku_id,warehouse_code,total_stock,available_stock,reserved_stock,seckill_locked_stock,sold_stock"

type scanner interface{ Scan(...any) error }

func scanStock(r scanner) (api.Stock, uint64, error) {
	var s api.Stock
	var ver uint64
	e := r.Scan(&s.SKU, &s.Warehouse, &s.Total, &s.Available, &s.Reserved, &s.Locked, &s.Sold, &ver)
	return s, ver, e
}
func (t Tx) Stock(sku uint64, lock bool) (api.Stock, uint64, error) {
	q := "SELECT " + stockFields + ",version FROM inventory_stock WHERE sku_id=? AND warehouse_code='DEFAULT'"
	if lock {
		q += " FOR UPDATE"
	}
	return scanStock(t.QueryRowContext(t.Ctx, q, sku))
}
func (t Tx) Move(sku uint64, no, op string, delta int64) error {
	old, v, e := t.Stock(sku, true)
	if errors.Is(e, sql.ErrNoRows) {
		if op != domain.Adjust || delta <= 0 {
			return api.ErrInsufficient
		}
		if e = t.exec("INSERT INTO inventory_stock(sku_id,warehouse_code) VALUES(?,'DEFAULT')", sku); e != nil {
			if mysqlCode(e, 1062) {
				return initRace
			}
			return e
		}
		old = api.Stock{SKU: sku, Warehouse: api.DefaultWarehouse}
	} else if e != nil {
		return e
	}
	next, e := domain.Move(old, op, delta)
	if e != nil {
		return e
	}
	if v == math.MaxUint64 {
		return api.ErrOverflow
	}
	e = t.exec(`UPDATE inventory_stock SET total_stock=?,available_stock=?,reserved_stock=?,sold_stock=?,seckill_locked_stock=?,version=version+1
 WHERE sku_id=? AND warehouse_code=? AND version=? AND available_stock=? AND reserved_stock=?`,
		next.Total, next.Available, next.Reserved, next.Sold, next.Locked, sku, old.Warehouse, v, old.Available, old.Reserved)
	if e != nil {
		return e
	}
	id, e := UUID()
	if e != nil {
		return e
	}
	kind := api.Normal
	if op == domain.LockStock || op == domain.UnlockStock || op == domain.SellStock {
		kind = api.Seckill
	}
	if op == domain.Adjust {
		kind = "ADJUSTMENT"
	}
	if op == domain.Reserve || op == domain.Confirm || op == domain.LockStock || op == domain.SellStock {
		delta = -delta
	}
	return t.exec(`INSERT INTO inventory_ledger(ledger_no,sku_id,warehouse_code,biz_type,biz_no,operation_type,quantity_delta,
 available_before,available_after,reserved_before,reserved_after,total_before,total_after,sold_before,sold_after,locked_before,locked_after)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, sku, old.Warehouse, kind, no, op, delta, old.Available, next.Available, old.Reserved, next.Reserved, old.Total, next.Total, old.Sold, next.Sold, old.Locked, next.Locked)
}
func (t Tx) Create(req api.ReserveRequest, digest []byte) (api.Reservation, bool, error) {
	var res api.Reservation
	no, e := UUID()
	if e != nil {
		return res, false, e
	}
	r, e := t.ExecContext(t.Ctx, `INSERT INTO inventory_reservation(reservation_no,biz_type,biz_no,user_id,request_digest,expire_at) VALUES(?,?,?,?,?,?)`, no, api.Normal, req.BizNo, req.UserID, digest, req.ExpireAt)
	if mysqlCode(e, 1062) {
		v, _, old, err := t.Reservation(req.BizNo, false)
		if err == nil && !bytes.Equal(digest, old) {
			err = api.ErrConflict
		}
		return v, false, err
	}
	if e = one(r, e); e != nil {
		return res, false, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return res, false, e
	}
	for _, x := range req.Items {
		if e = t.exec("INSERT INTO inventory_reservation_item(reservation_id,sku_id,warehouse_code,quantity,source_type) VALUES(?,?,?,?,?)", id, x.SKU, x.Warehouse, x.Quantity, api.Normal); e != nil {
			return res, false, e
		}
	}
	return api.Reservation{No: no, BizNo: req.BizNo, Status: api.Reserved, Items: req.Items}, true, nil
}
func (t Tx) Reservation(key string, lockByNo bool) (api.Reservation, uint64, []byte, error) {
	var v api.Reservation
	var id uint64
	var digest []byte
	q := "SELECT id,reservation_no,biz_no,status,request_digest FROM inventory_reservation WHERE biz_type='NORMAL' AND "
	if lockByNo {
		q += "reservation_no=? FOR UPDATE"
	} else {
		q += "biz_no=?"
	}
	e := t.QueryRowContext(t.Ctx, q, key).Scan(&id, &v.No, &v.BizNo, &v.Status, &digest)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	if e == nil {
		v.Items, e = t.lines(id)
	}
	return v, id, digest, e
}
func (t Tx) lines(id uint64) ([]api.Line, error) {
	r, e := t.QueryContext(t.Ctx, "SELECT sku_id,warehouse_code,quantity FROM inventory_reservation_item WHERE reservation_id=? ORDER BY sku_id,warehouse_code", id)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	var items []api.Line
	for r.Next() {
		var l api.Line
		if e = r.Scan(&l.SKU, &l.Warehouse, &l.Quantity); e != nil {
			return nil, e
		}
		if l.Warehouse != api.DefaultWarehouse {
			return nil, api.ErrInvalid
		}
		items = append(items, l)
	}
	if e = r.Err(); e != nil {
		return nil, e
	}
	if len(items) == 0 {
		return nil, errors.New("empty reservation")
	}
	return items, nil
}
func (t Tx) Finish(id uint64, status string, at time.Time) error {
	field := "confirmed_at"
	if status == api.Released {
		field = "released_at"
	}
	return t.exec("UPDATE inventory_reservation SET status=?,"+field+"=? WHERE id=? AND status='RESERVED'", status, at, id)
}
