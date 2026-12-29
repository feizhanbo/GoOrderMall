package infrastructure

import (
	"context"
	"database/sql"
	"ordersys/internal/modules/point/api"
	"ordersys/internal/modules/point/domain"
)

func (s Store) PointPage(ctx context.Context, after uint64, limit int) ([]api.Check, error) {
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, "SELECT id,user_id,version,available_points,frozen_points,total_earned_points,total_spent_points FROM point_account WHERE id>? ORDER BY id LIMIT ?", after, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var checks []api.Check
	var balances []api.Account
	for rows.Next() {
		var c api.Check
		var a api.Account
		if e = rows.Scan(&c.ID, &c.User, &c.Version, &a.Available, &a.Frozen, &a.Earned, &a.Spent); e != nil {
			return nil, e
		}
		checks = append(checks, c)
		balances = append(balances, a)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	for i, c := range checks {
		checks[i].Valid, e = replay(ctx, tx, c, balances[i])
		if e != nil {
			return nil, e
		}
	}
	return checks, tx.Commit()
}
func replay(ctx context.Context, tx *sql.Tx, c api.Check, want api.Account) (bool, error) {
	rows, e := tx.QueryContext(ctx, "SELECT change_type,points,available_before,frozen_before,available_after,frozen_after,delta_available,delta_frozen FROM point_ledger WHERE user_id=? ORDER BY id", c.User)
	if e != nil {
		return false, e
	}
	defer rows.Close()
	var a api.Account
	var count uint64
	for rows.Next() {
		var op string
		var n, x, y, z, w, da, df int64
		if e = rows.Scan(&op, &n, &x, &y, &z, &w, &da, &df); e != nil {
			return false, e
		}
		b, err := domain.Move(a, op, n)
		if err != nil || x != a.Available || y != a.Frozen || z != b.Available || w != b.Frozen || z-x != da || w-y != df {
			return false, nil
		}
		a = b
		count++
	}
	return count == c.Version && a == want, rows.Err()
}
