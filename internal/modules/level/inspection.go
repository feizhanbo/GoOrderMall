package level

import (
	"context"
	"database/sql"
	"ordersys/internal/modules/level/api"
	"ordersys/internal/modules/level/domain"
)

// A repeatable snapshot avoids comparing a balance with a newer journal.
func (s Service) LevelPage(ctx context.Context, after uint64, limit int) ([]api.Check, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var rules api.Rules
	rows, e := tx.QueryContext(ctx, "SELECT v.version_code,r.level_code,r.level_name,r.min_contribution_amount DIV 100,r.weight FROM level_rule_version v JOIN level_rule r ON r.rule_version_id=v.id WHERE v.active_key=1 ORDER BY r.sort_order")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var r api.Rule
		if e = rows.Scan(&rules.Version, &r.Code, &r.Name, &r.Minimum, &r.Weight); e != nil {
			return nil, e
		}
		rules.Rules = append(rules.Rules, r)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if !domain.Valid(rules.Rules) {
		return nil, api.Invalid
	}
	rows, e = tx.QueryContext(ctx, `SELECT u.id,u.user_id,u.level_code,u.level_name,u.contribution_amount,COALESCE(v.version_code,''),u.contribution_amount=COALESCE((SELECT SUM(l.change_amount) FROM level_contribution_ledger l WHERE l.user_id=u.user_id),0)
 FROM level_user u LEFT JOIN level_rule_version v ON u.rule_version_id=v.id WHERE u.id>? ORDER BY u.id LIMIT ?`, after, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []api.Check
	for rows.Next() {
		var x api.Check
		var code, name, v string
		var n uint64
		if e = rows.Scan(&x.ID, &x.User, &code, &name, &n, &v, &x.Valid); e != nil {
			return nil, e
		}
		want := domain.Match(rules, n)
		x.Valid = x.Valid && v == rules.Version && code == want.Code && name == want.Name
		out = append(out, x)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	return out, tx.Commit()
}
