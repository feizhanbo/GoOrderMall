package infrastructure

import (
	"database/sql"
	"errors"
	"math"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
	"strconv"
)

func (t Tx) Quota(k api.QuotaKey, lock bool) (api.Quota, error) {
	return t.readQuota(k, lock, lock)
}

// Reservations change only an existing quota. Never acquire a stock
// lock after taking this lock. Allocation and stock moves lock stock first.
func (t Tx) ReservationQuota(k api.QuotaKey) (api.Quota, error) {
	return t.readQuota(k, true, false)
}
func (t Tx) readQuota(k api.QuotaKey, lock, stock bool) (api.Quota, error) {
	v := api.Quota{QuotaKey: k}
	query := `SELECT total_quota,available_quota,reserved_quota,sold_quota,released_quota,status,version,close_version
 FROM inventory_seckill_quota WHERE session_id=? AND sku_id=? AND warehouse_code=?`
	if stock {
		// Serialize creation too, before the first quota row exists.
		if _, _, err := t.Stock(k.SKU, true); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return v, err
		}
	}
	if lock {
		query += " FOR UPDATE"
	}
	err := t.QueryRowContext(t.Ctx, query, k.SessionID, k.SKU, k.Warehouse).Scan(&v.Total, &v.Available, &v.Reserved, &v.Sold, &v.Released, &v.Status, &v.Version, &v.CloseVersion)
	if errors.Is(err, sql.ErrNoRows) {
		err = api.ErrMissing
	}
	return v, err
}

func (t Tx) Receipt(k api.QuotaKey, op, key string) (api.QuotaReceipt, error) {
	var r api.QuotaReceipt
	err := t.QueryRowContext(t.Ctx, `SELECT ledger_no,version,IF(released_after>released_before,'STOCK',IF(available_after>available_before,'QUOTA',''))
 FROM inventory_seckill_ledger WHERE session_id=? AND sku_id=? AND warehouse_code=? AND operation_type=? AND operation_key=?`, k.SessionID, k.SKU, k.Warehouse, op, key).Scan(&r.LedgerNo, &r.Version, &r.ReturnTo)
	if op != domain.Release {
		r.ReturnTo = ""
	}
	return r, err
}

func (t Tx) SaveQuota(old, q api.Quota, op, key, no, stock string, n uint64) (api.QuotaReceipt, error) {
	var r api.QuotaReceipt
	var err error
	if op == domain.Allocate {
		err = t.exec(`INSERT INTO inventory_seckill_quota(session_id,sku_id,warehouse_code,total_quota,available_quota,version) VALUES(?,?,?,?,?,?)`, q.SessionID, q.SKU, q.Warehouse, n, n, q.Version)
	} else {
		err = t.exec(`UPDATE inventory_seckill_quota SET available_quota=?,reserved_quota=?,sold_quota=?,released_quota=?,status=?,version=?,close_version=?
 WHERE session_id=? AND sku_id=? AND warehouse_code=? AND version=? AND status=? AND available_quota=? AND reserved_quota=?`,
			q.Available, q.Reserved, q.Sold, q.Released, q.Status, q.Version, q.CloseVersion, q.SessionID, q.SKU, q.Warehouse, old.Version, old.Status, old.Available, old.Reserved)
	}
	if err != nil {
		return r, err
	}
	id, err := UUID()
	if err != nil {
		return r, err
	}
	if op == domain.Stop {
		n = 0
	}
	if op == domain.Drain {
		n = old.Available
	}
	err = t.exec(`INSERT INTO inventory_seckill_ledger(ledger_no,session_id,sku_id,warehouse_code,operation_type,operation_key,reservation_no,quantity,
 available_before,reserved_before,sold_before,released_before,available_after,reserved_after,sold_after,released_after,version)
 VALUES(?,?,?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,?,?,?)`, id, q.SessionID, q.SKU, q.Warehouse, op, key, no, n, old.Available, old.Reserved, old.Sold, old.Released, q.Available, q.Reserved, q.Sold, q.Released, q.Version)
	if err != nil {
		return r, err
	}
	// inventory_ledger is signed; preserve the entire unsigned allocation.
	for i := 0; stock != "" && n > 0; i++ {
		part := n
		if part > math.MaxInt64 {
			part = math.MaxInt64
		}
		biz := id
		if i > 0 {
			biz += "-" + strconv.Itoa(i)
		}
		if err = t.Move(q.SKU, biz, stock, int64(part)); err != nil {
			return r, err
		}
		n -= part
	}
	if op == domain.Reserve {
		return api.QuotaReceipt{LedgerNo: id, Version: q.Version}, nil
	}
	return t.Receipt(q.QuotaKey, op, key)
}

func (t Tx) QuotaReservation(request string, lock bool) (api.QuotaReservation, uint64, error) {
	var v api.QuotaReservation
	var id uint64
	query := `SELECT r.id,r.seckill_request_no,r.biz_no,r.user_id,r.reservation_no,r.status,i.sku_id,i.warehouse_code,i.seckill_session_id,i.quantity
 FROM inventory_reservation r JOIN inventory_reservation_item i ON i.reservation_id=r.id
 WHERE r.seckill_request_no=? AND r.biz_type='SECKILL' AND i.source_type='SECKILL'`
	if lock {
		query += " FOR UPDATE"
	}
	e := t.QueryRowContext(t.Ctx, query, request).Scan(&id, &v.RequestNo, &v.OrderNo, &v.UserID, &v.No, &v.Status, &v.SKU, &v.Warehouse, &v.SessionID, &v.Quantity)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	return v, id, e
}
func (t Tx) InsertQuotaReservation(v api.QuotaReservation, hash []byte) error {
	r, e := t.ExecContext(t.Ctx, `INSERT INTO inventory_reservation(reservation_no,biz_type,biz_no,user_id,request_digest,seckill_request_no,status) VALUES(?,'SECKILL',?,?,?,?,?)`, v.No, v.OrderNo, v.UserID, hash, v.RequestNo, v.Status)
	if mysqlCode(e, 1062) {
		return api.ErrConflict
	}
	if e = one(r, e); e != nil {
		return e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return e
	}
	return t.exec(`INSERT INTO inventory_reservation_item(reservation_id,sku_id,warehouse_code,quantity,source_type,seckill_session_id) VALUES(?,?,?,?,'SECKILL',?)`, id, v.SKU, v.Warehouse, v.Quantity, v.SessionID)
}

// Serialize even a cancellation that arrives before the first allocation.
func (t Tx) Fence(k api.QuotaKey, cancel bool) error {
	r, e := t.ExecContext(t.Ctx, `INSERT INTO inventory_allocation_fence(session_id,sku_id,warehouse_code,cancelled) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE cancelled=GREATEST(cancelled,?)`, k.SessionID, k.SKU, k.Warehouse, cancel, cancel)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n > 2 {
		return api.ErrConflict
	}
	var closed bool
	e = t.QueryRowContext(t.Ctx, "SELECT cancelled FROM inventory_allocation_fence WHERE session_id=? AND sku_id=? AND warehouse_code=? FOR UPDATE", k.SessionID, k.SKU, k.Warehouse).Scan(&closed)
	if e == nil && closed && !cancel {
		return api.ErrTerminal
	}
	return e
}
