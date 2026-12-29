package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	driver "github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/admin/application"
	"ordersys/internal/modules/admin/domain"
	"time"
)

type Store struct{ DB *sql.DB }
type transaction struct {
	tx  *sql.Tx
	ctx context.Context
}

func storage(e error) error {
	if e == nil {
		return nil
	}
	var f *api.Fault
	if errors.As(e, &f) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return api.Fail("UNAUTHORIZED")
	}
	var m *driver.MySQLError
	if errors.As(e, &m) && m.Number == 1062 {
		return api.Fail("CONFLICT")
	}
	return &api.Fault{Code: "SYSTEM_BUSY", Cause: fmt.Errorf("administrator storage: %w", e)}
}
func (s Store) Check(ctx context.Context) error {
	for _, q := range []string{"SELECT id,username,password_hash,status,deleted_at,last_login_at FROM admin_account LIMIT 0", "SELECT id,admin_id,created_at,expires_at,revoked_at,revoke_reason,updated_at FROM admin_session LIMIT 0", "SELECT id,session_id,token_hash,issued_at,used_at FROM admin_refresh_token LIMIT 0", "SELECT role_code FROM admin_role LIMIT 0", "SELECT permission_code FROM admin_permission LIMIT 0", "SELECT admin_id,role_code FROM admin_account_role LIMIT 0", "SELECT role_code,permission_code FROM admin_role_permission LIMIT 0"} {
		rows, e := s.DB.QueryContext(ctx, q)
		if e != nil {
			return storage(e)
		}
		if e = rows.Close(); e != nil {
			return storage(e)
		}
	}
	expected := map[string]bool{"SUPER_ADMIN:inventory.read": true, "SUPER_ADMIN:inventory.adjust": true, "INVENTORY_OPERATOR:inventory.read": true, "INVENTORY_OPERATOR:inventory.adjust": true, "AUDITOR:inventory.read": true, "PRODUCT_OPERATOR:inventory.read": true, "SUPER_ADMIN:product.read": true, "SUPER_ADMIN:product.write": true, "SUPER_ADMIN:audit.read": true, "SUPER_ADMIN:admin.manage": true, "PRODUCT_OPERATOR:product.read": true, "PRODUCT_OPERATOR:product.write": true, "AUDITOR:audit.read": true}
	rows, e := s.DB.QueryContext(ctx, "SELECT role_code,permission_code FROM admin_role_permission")
	if e != nil {
		return storage(e)
	}
	defer rows.Close()
	for rows.Next() {
		var role, permission string
		if e = rows.Scan(&role, &permission); e != nil {
			return storage(e)
		}
		key := role + ":" + permission
		if !expected[key] {
			return api.Fail("SYSTEM_BUSY")
		}
		delete(expected, key)
	}
	if e = rows.Err(); e != nil {
		return storage(e)
	}
	if len(expected) != 0 {
		return api.Fail("SYSTEM_BUSY")
	}
	return nil
}

type scanner interface{ Scan(...interface{}) error }

func scanUser(row scanner) (domain.Admin, error) {
	var u domain.Admin

	var deleted sql.NullTime
	e := row.Scan(&u.ID, &u.Username, &u.Hash, &u.Status, &deleted)
	u.Deleted = deleted.Valid
	return u, storage(e)
}

const userFields = "id,username,password_hash,status,deleted_at"

func (s Store) Find(ctx context.Context, account string) (domain.Admin, error) {
	return scanUser(s.DB.QueryRowContext(ctx, "SELECT "+userFields+" FROM admin_account WHERE username=?", account))
}
func (s Store) Locate(ctx context.Context, hash []byte) (domain.Refresh, error) {
	var r domain.Refresh
	e := s.DB.QueryRowContext(ctx, `SELECT t.id,t.session_id,s.admin_id,t.used_at IS NOT NULL FROM admin_refresh_token t JOIN admin_session s ON s.id=t.session_id WHERE t.token_hash=?`, hash).Scan(&r.ID, &r.SessionID, &r.AdminID, &r.Used)
	return r, storage(e)
}
func (s Store) Within(ctx context.Context, fn func(application.Tx) error) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return storage(e)
	}
	defer tx.Rollback()
	if e = fn(&transaction{tx, ctx}); e != nil {
		return storage(e)
	}
	return storage(tx.Commit())
}
func (t *transaction) Now() (time.Time, error) {
	var at time.Time
	e := t.tx.QueryRowContext(t.ctx, "SELECT UTC_TIMESTAMP(3)").Scan(&at)
	return at, storage(e)
}
func (t *transaction) User(id uint64) (domain.Admin, error) {
	u, err := scanUser(t.tx.QueryRowContext(t.ctx, "SELECT "+userFields+" FROM admin_account WHERE id=? FOR UPDATE", id))
	if err != nil {
		return u, err
	}
	rows, err := t.tx.QueryContext(t.ctx, "SELECT role_code FROM admin_account_role WHERE admin_id=? ORDER BY role_code", id)
	if err != nil {
		return u, storage(err)
	}
	defer rows.Close()
	u.Roles = []string{}
	for rows.Next() {
		var role string
		if err = rows.Scan(&role); err != nil {
			return u, storage(err)
		}
		u.Roles = append(u.Roles, role)
	}
	return u, storage(rows.Err())
}
func (t *transaction) Session(id uint64) (domain.Session, error) {
	var s domain.Session
	e := t.tx.QueryRowContext(t.ctx, "SELECT id,admin_id,expires_at,revoked_at IS NOT NULL FROM admin_session WHERE id=? FOR UPDATE", id).Scan(&s.ID, &s.AdminID, &s.Expires, &s.Revoked)
	return s, storage(e)
}
func (t *transaction) Refresh(hash []byte) (domain.Refresh, error) {
	var r domain.Refresh
	e := t.tx.QueryRowContext(t.ctx, "SELECT id,session_id,used_at IS NOT NULL FROM admin_refresh_token WHERE token_hash=? FOR UPDATE", hash).Scan(&r.ID, &r.SessionID, &r.Used)
	return r, storage(e)
}
func (t *transaction) NewSession(id uint64, now, expires time.Time) (domain.Session, error) {
	r, e := t.tx.ExecContext(t.ctx, "INSERT INTO admin_session(admin_id,created_at,expires_at,updated_at) VALUES(?,?,?,?)", id, now, expires, now)
	if e != nil {
		return domain.Session{}, storage(e)
	}
	if e = one(r, nil); e != nil {
		return domain.Session{}, e
	}
	sid, e := r.LastInsertId()
	return domain.Session{ID: uint64(sid), AdminID: id, Expires: expires}, storage(e)
}
func one(r sql.Result, e error) error {
	if e != nil {
		return storage(e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return storage(e)
	}
	if n != 1 {
		return api.Fail("UNAUTHORIZED")
	}
	return nil
}
func (t *transaction) InsertRefresh(sid uint64, hash []byte, now time.Time) error {
	return one(t.tx.ExecContext(t.ctx, "INSERT INTO admin_refresh_token(session_id,token_hash,issued_at) VALUES(?,?,?)", sid, hash, now))
}
func (t *transaction) UseRefresh(id uint64, now time.Time) error {
	return one(t.tx.ExecContext(t.ctx, "UPDATE admin_refresh_token SET used_at=? WHERE id=? AND used_at IS NULL", now, id))
}
func (t *transaction) Revoke(id uint64, now time.Time, reason string) error {
	return one(t.tx.ExecContext(t.ctx, "UPDATE admin_session SET revoked_at=?,revoke_reason=?,updated_at=? WHERE id=? AND revoked_at IS NULL", now, reason, now, id))
}
func (t *transaction) LoginAt(id uint64, now time.Time) error {
	r, e := t.tx.ExecContext(t.ctx, "UPDATE admin_account SET last_login_at=? WHERE id=?", now, id)
	return changed(r, e)
}

// User row was locked and verified; a same-value write can legitimately affect zero rows.
func changed(r sql.Result, e error) error {
	if e != nil {
		return storage(e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return storage(e)
	}
	if n > 1 {
		return api.Fail("SYSTEM_BUSY")
	}
	return nil
}
func (t *transaction) Permission(id uint64, permission string) (bool, error) {
	if permission == "level.publish" || permission == "seckill.manage" || permission == "tasks.manage" || permission == "mock.payment.trigger" || permission == "order.exceptions.read" || permission == "refund.manage" {
		var allowed bool
		err := t.tx.QueryRowContext(t.ctx, "SELECT EXISTS(SELECT 1 FROM admin_account_role WHERE admin_id=? AND role_code='SUPER_ADMIN')", id).Scan(&allowed)
		return allowed, storage(err)
	}
	var n int
	err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM admin_account_role a JOIN admin_role_permission p ON p.role_code=a.role_code WHERE a.admin_id=? AND p.permission_code=?`, id, permission).Scan(&n)
	return n > 0, storage(err)
}
