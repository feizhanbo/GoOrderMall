package infrastructure

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/point/api"
	"ordersys/internal/modules/point/domain"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
	"time"
)

type Store struct{ DB *sql.DB }

func uuid() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func one(res sql.Result, e error) error {
	if e != nil {
		var m *mysql.MySQLError
		if errors.As(e, &m) && m.Number == 1062 {
			return api.ErrConflict
		}
		return fmt.Errorf("point mutation: %w", e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return api.ErrConflict
	}
	return nil
}
func (s Store) write(ctx context.Context, u uint64, f func(*sql.Tx, api.Account) error) error {
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return e
	}
	defer tx.Rollback()
	res, e := tx.ExecContext(ctx, "INSERT INTO point_account(user_id) VALUES (?) ON DUPLICATE KEY UPDATE user_id=user_id", u)
	if e != nil {
		return e
	}
	if n, e := res.RowsAffected(); e != nil || n > 1 {
		return fmt.Errorf("point init count %d: %v", n, e)
	}
	var a api.Account
	if e = tx.QueryRowContext(ctx, "SELECT available_points,frozen_points,total_earned_points,total_spent_points FROM point_account WHERE user_id=? FOR UPDATE", u).Scan(&a.Available, &a.Frozen, &a.Earned, &a.Spent); e != nil {
		return e
	}
	if e = f(tx, a); e != nil {
		return e
	}
	return tx.Commit()
}
func (s Store) Account(ctx context.Context, u uint64) (a api.Account, e error) {
	e = s.write(ctx, u, func(_ *sql.Tx, v api.Account) error { a = v; return nil })
	return
}

const fields = "ledger_no,change_type,points,available_after,frozen_after,source_type,source_no,remark,created_at,user_id,idempotency_key"

type scanner interface{ Scan(...any) error }

func read(row scanner) (v api.Entry, u uint64, key string, e error) {
	e = row.Scan(&v.No, &v.Action, &v.Amount, &v.Available, &v.Frozen, &v.Kind, &v.Source, &v.Description, &v.At.Time, &u, &key)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	v.Balance = v.Available + v.Frozen
	return
}

const lookup = "SELECT " + fields + " FROM point_ledger WHERE source_type=? AND source_no=? AND change_type=?"

func (s Store) Operation(ctx context.Context, k, v, op string) (api.Entry, error) {
	x, _, _, e := read(s.DB.QueryRowContext(ctx, lookup, k, v, op))
	return x, e
}
func (s Store) Ledgers(ctx context.Context, u uint64, p, size int) (api.Page, error) {
	v := api.Page{Items: []api.Entry{}, Page: p, Size: size}
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return v, e
	}
	defer tx.Rollback()
	if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM point_ledger WHERE user_id=?", u).Scan(&v.Total); e != nil {
		return v, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT "+fields+" FROM point_ledger WHERE user_id=? ORDER BY id DESC LIMIT ? OFFSET ?", u, size, int64(p-1)*int64(size))
	if e != nil {
		return v, e
	}
	defer rows.Close()
	for rows.Next() {
		x, _, _, err := read(rows)
		if err != nil {
			return v, err
		}
		v.Items = append(v.Items, x)
	}
	if e = rows.Err(); e != nil {
		return v, e
	}
	return v, tx.Commit()
}
func (s Store) Grant(ctx context.Context, r api.Request, d time.Duration) (v api.Entry, err error) {
	err = s.write(ctx, r.User, func(tx *sql.Tx, a api.Account) error {
		old, u, key, e := read(tx.QueryRowContext(ctx, lookup, r.Kind, r.Source, "GRANT"))
		if e == nil {
			if u != r.User || key != r.Key || old.Amount != r.Points || old.Description != r.Description {
				return api.ErrConflict
			}
			v = old
			return nil
		}
		if e != api.ErrMissing {
			return e
		}
		v, e = post(ctx, tx, a, r, "GRANT", "PointGranted", "", d)
		return e
	})
	if err != nil {
		return api.Entry{}, err
	}
	return
}
func post(ctx context.Context, tx *sql.Tx, a api.Account, r api.Request, op, name, freeze string, d time.Duration) (api.Entry, error) {
	var v api.Entry
	b, e := domain.Move(a, op, r.Points)
	if e != nil {
		return v, e
	}
	no, e := uuid()
	if e != nil {
		return v, e
	}
	if e = one(tx.ExecContext(ctx, "UPDATE point_account SET available_points=?,frozen_points=?,total_earned_points=?,total_spent_points=?,version=version+1 WHERE user_id=? AND available_points=? AND frozen_points=?", b.Available, b.Frozen, b.Earned, b.Spent, r.User, a.Available, a.Frozen)); e != nil {
		return v, e
	}
	if e = one(tx.ExecContext(ctx, `INSERT INTO point_ledger(ledger_no,user_id,change_type,points,delta_available,delta_frozen,available_before,available_after,frozen_before,frozen_after,source_type,source_no,idempotency_key,remark) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, no, r.User, op, r.Points, b.Available-a.Available, b.Frozen-a.Frozen, a.Available, b.Available, a.Frozen, b.Frozen, r.Kind, r.Source, r.Key, r.Description)); e != nil {
		return v, e
	}
	v, _, _, e = read(tx.QueryRowContext(ctx, lookup, r.Kind, r.Source, op))
	if e != nil || name == "" {
		return v, e
	}
	payload := map[string]any{"ledger_no": no, "user_id": strconv.FormatUint(r.User, 10), "biz_type": r.Kind, "biz_no": r.Source, "points": r.Points}
	if freeze != "" {
		payload["freeze_no"] = freeze
	}
	raw, e := json.Marshal(payload)
	if e != nil {
		return v, e
	}
	writer, e := outbox.Bind(tx, d)
	if e != nil {
		return v, e
	}
	return v, writer.Append(ctx, outbox.Record{RoutingKey: routes[name], Envelope: event.Envelope{EventID: no, EventType: name, Producer: "point", EventVersion: 1, AggregateType: "point_ledger", AggregateID: contract.ID(no), TraceID: r.Trace, OccurredAt: v.At, Payload: raw}})
}

var routes = map[string]string{"PointGranted": "point.granted.v1", "PointFreezeConsumed": "point.freeze.consumed.v1", "PointFreezeReleased": "point.freeze.released.v1"}
