package infrastructure

import (
	"database/sql"
	"errors"
	"ordersys/internal/modules/user/api"
	"ordersys/internal/modules/user/domain"
)

const addressFields = "id,receiver_name,receiver_mobile,province,city,district,detail_address,postal_code,is_default"
const ownedAddress = " FROM user_address WHERE user_id=? AND deleted_at IS NULL"

func scanAddress(row scanner) (domain.Address, error) {
	var a domain.Address
	err := row.Scan(&a.ID, &a.RecipientName, &a.Phone, &a.Province, &a.City, &a.District, &a.Detail, &a.PostalCode, &a.Default)
	if errors.Is(err, sql.ErrNoRows) {
		return a, api.Fail("RESOURCE_NOT_FOUND")
	}
	return a, storage(err)
}
func (t *transaction) Address(uid, id uint64) (domain.Address, error) {
	return scanAddress(t.tx.QueryRowContext(t.ctx, "SELECT "+addressFields+ownedAddress+" AND id=?", uid, id))
}
func (t *transaction) Addresses(uid uint64) ([]domain.Address, error) {
	rows, e := t.tx.QueryContext(t.ctx, "SELECT "+addressFields+ownedAddress+" ORDER BY is_default DESC,created_at DESC,id DESC", uid)
	if e != nil {
		return nil, storage(e)
	}
	defer rows.Close()
	var result []domain.Address
	for rows.Next() {
		a, e := scanAddress(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, a)
	}
	return result, storage(rows.Err())
}

// The parent row is already locked. Point locks avoid locking empty index
// ranges shared with other users during concurrent first inserts.
func (t *transaction) LockAddresses(uid, target uint64) (int, []domain.Address, error) {
	rows, e := t.tx.QueryContext(t.ctx, "SELECT id,is_default"+ownedAddress+" ORDER BY id", uid)
	if e != nil {
		return 0, nil, storage(e)
	}
	defer rows.Close()
	count := 0
	var ids []uint64
	for rows.Next() {
		var id uint64
		var current bool
		if e = rows.Scan(&id, &current); e != nil {
			return 0, nil, storage(e)
		}
		count++
		if current || id == target {
			ids = append(ids, id)
		}
	}
	if e = rows.Err(); e != nil {
		return 0, nil, storage(e)
	}
	var result []domain.Address
	for _, id := range ids {
		a, e := scanAddress(t.tx.QueryRowContext(t.ctx, "SELECT "+addressFields+ownedAddress+" AND id=? FOR UPDATE", uid, id))
		if e != nil {
			return 0, nil, e
		}
		result = append(result, a)
	}
	return count, result, nil
}
func (t *transaction) InsertAddress(uid uint64, a domain.Address) (uint64, error) {
	r, e := t.tx.ExecContext(t.ctx, "INSERT INTO user_address(user_id,receiver_name,receiver_mobile,province,city,district,detail_address,postal_code,is_default) VALUES(?,?,?,?,?,?,?,?,?)", uid, a.RecipientName, a.Phone, a.Province, a.City, a.District, a.Detail, a.PostalCode, a.Default)
	if e != nil {
		return 0, storage(e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return 0, storage(e)
	}
	if n != 1 {
		return 0, api.Fail("SYSTEM_BUSY")
	}
	id, e := r.LastInsertId()
	return uint64(id), storage(e)
}
func (t *transaction) SaveAddress(uid uint64, a domain.Address) error {
	return changed(t.tx.ExecContext(t.ctx, "UPDATE user_address SET receiver_name=?,receiver_mobile=?,province=?,city=?,district=?,detail_address=?,postal_code=?,is_default=? WHERE user_id=? AND id=? AND deleted_at IS NULL", a.RecipientName, a.Phone, a.Province, a.City, a.District, a.Detail, a.PostalCode, a.Default, uid, a.ID))
}
func (t *transaction) RemoveAddress(uid, id uint64) error {
	r, e := t.tx.ExecContext(t.ctx, "UPDATE user_address SET deleted_at=UTC_TIMESTAMP(3),is_default=0 WHERE user_id=? AND id=? AND deleted_at IS NULL", uid, id)
	if e != nil {
		return storage(e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return storage(e)
	}
	if n != 1 {
		return api.Fail("RESOURCE_NOT_FOUND")
	}
	return nil
}
