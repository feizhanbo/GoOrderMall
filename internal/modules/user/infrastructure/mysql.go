package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	driver "github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/user/api"
	"ordersys/internal/modules/user/application"
	"ordersys/internal/modules/user/domain"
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
	return &api.Fault{Code: "SYSTEM_BUSY", Cause: fmt.Errorf("user storage: %w", e)}
}
func (s Store) Check(ctx context.Context) error {
	for _, q := range []string{"SELECT " + addressFields + ",user_id,created_at,updated_at,deleted_at FROM user_address LIMIT 0", "SELECT id,user_no,username,password_hash,status,nickname,avatar_url,deleted_at,last_login_at FROM user_user LIMIT 0", "SELECT id,user_id,created_at,expires_at,revoked_at,revoke_reason,updated_at FROM user_session LIMIT 0", "SELECT id,session_id,token_hash,issued_at,used_at FROM user_refresh_token LIMIT 0"} {
		rows, e := s.DB.QueryContext(ctx, q)
		if e != nil {
			return storage(e)
		}
		if e = rows.Close(); e != nil {
			return storage(e)
		}
	}
	return nil
}

type scanner interface{ Scan(...interface{}) error }

func scanUser(row scanner) (domain.User, error) {
	var u domain.User
	var nick, avatar sql.NullString
	var deleted sql.NullTime
	e := row.Scan(&u.ID, &u.Username, &u.Hash, &u.Status, &nick, &avatar, &deleted)
	if nick.Valid {
		u.Nickname = &nick.String
	}
	if avatar.Valid {
		u.AvatarURL = &avatar.String
	}
	u.Deleted = deleted.Valid
	return u, storage(e)
}

const userFields = "id,username,password_hash,status,nickname,avatar_url,deleted_at"

func (s Store) Find(ctx context.Context, account string) (domain.User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, "SELECT "+userFields+" FROM user_user WHERE username=?", account))
}
func (s Store) Locate(ctx context.Context, hash []byte) (domain.Refresh, error) {
	var r domain.Refresh
	e := s.DB.QueryRowContext(ctx, `SELECT t.id,t.session_id,s.user_id,t.used_at IS NOT NULL FROM user_refresh_token t JOIN user_session s ON s.id=t.session_id WHERE t.token_hash=?`, hash).Scan(&r.ID, &r.SessionID, &r.UserID, &r.Used)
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
func (t *transaction) Create(no, name, hash string) (domain.User, error) {
	r, e := t.tx.ExecContext(t.ctx, "INSERT INTO user_user(user_no,username,password_hash) VALUES(?,?,?)", no, name, hash)
	if e != nil {
		return domain.User{}, storage(e)
	}
	if e = one(r, nil); e != nil {
		return domain.User{}, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return domain.User{}, storage(e)
	}
	return t.User(uint64(id))
}
func (t *transaction) User(id uint64) (domain.User, error) {
	return scanUser(t.tx.QueryRowContext(t.ctx, "SELECT "+userFields+" FROM user_user WHERE id=? FOR UPDATE", id))
}
func (t *transaction) Session(id uint64) (domain.Session, error) {
	var s domain.Session
	e := t.tx.QueryRowContext(t.ctx, "SELECT id,user_id,expires_at,revoked_at IS NOT NULL FROM user_session WHERE id=? FOR UPDATE", id).Scan(&s.ID, &s.UserID, &s.Expires, &s.Revoked)
	return s, storage(e)
}
func (t *transaction) Refresh(hash []byte) (domain.Refresh, error) {
	var r domain.Refresh
	e := t.tx.QueryRowContext(t.ctx, "SELECT id,session_id,used_at IS NOT NULL FROM user_refresh_token WHERE token_hash=? FOR UPDATE", hash).Scan(&r.ID, &r.SessionID, &r.Used)
	return r, storage(e)
}
func (t *transaction) NewSession(id uint64, now, expires time.Time) (domain.Session, error) {
	r, e := t.tx.ExecContext(t.ctx, "INSERT INTO user_session(user_id,created_at,expires_at,updated_at) VALUES(?,?,?,?)", id, now, expires, now)
	if e != nil {
		return domain.Session{}, storage(e)
	}
	if e = one(r, nil); e != nil {
		return domain.Session{}, e
	}
	sid, e := r.LastInsertId()
	return domain.Session{ID: uint64(sid), UserID: id, Expires: expires}, storage(e)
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
	return one(t.tx.ExecContext(t.ctx, "INSERT INTO user_refresh_token(session_id,token_hash,issued_at) VALUES(?,?,?)", sid, hash, now))
}
func (t *transaction) UseRefresh(id uint64, now time.Time) error {
	return one(t.tx.ExecContext(t.ctx, "UPDATE user_refresh_token SET used_at=? WHERE id=? AND used_at IS NULL", now, id))
}
func (t *transaction) Revoke(id uint64, now time.Time, reason string) error {
	return one(t.tx.ExecContext(t.ctx, "UPDATE user_session SET revoked_at=?,revoke_reason=?,updated_at=? WHERE id=? AND revoked_at IS NULL", now, reason, now, id))
}
func (t *transaction) LoginAt(id uint64, now time.Time) error {
	r, e := t.tx.ExecContext(t.ctx, "UPDATE user_user SET last_login_at=? WHERE id=?", now, id)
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
func (t *transaction) Profile(id uint64, nick, avatar *string) error {
	return changed(t.tx.ExecContext(t.ctx, "UPDATE user_user SET nickname=?,avatar_url=? WHERE id=?", nick, avatar, id))
}
func (t *transaction) Status(id uint64, status string, now time.Time) error {
	if e := changed(t.tx.ExecContext(t.ctx, "UPDATE user_user SET status=? WHERE id=?", status, id)); e != nil {
		return e
	}
	if status != "NORMAL" {
		r, e := t.tx.ExecContext(t.ctx, "UPDATE user_session SET revoked_at=?,revoke_reason='ACCOUNT_STATUS',updated_at=? WHERE user_id=? AND revoked_at IS NULL", now, now, id)
		if e != nil {
			return storage(e)
		}
		_, e = r.RowsAffected()
		return storage(e)
	}
	return nil
}
