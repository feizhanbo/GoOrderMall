package infrastructure

import (
	"context"
	"database/sql"
	"ordersys/internal/modules/order/api"
)

func (s Store) ClaimContribution(ctx context.Context) (api.Contribution, bool, error) {
	var f api.Contribution
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return f, false, e
	}
	defer tx.Rollback()
	e = tx.QueryRowContext(ctx, "SELECT id,user_id,kind,source_no,order_no,amount FROM order_contribution_fact WHERE posted=0 AND next_at<=UTC_TIMESTAMP(3) ORDER BY next_at,id LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&f.ID, &f.User, &f.Kind, &f.Source, &f.Order, &f.Amount)
	if e == sql.ErrNoRows {
		return f, false, nil
	}
	if e != nil {
		return f, false, e
	}
	if e = One(tx.ExecContext(ctx, "UPDATE order_contribution_fact SET next_at=DATE_ADD(UTC_TIMESTAMP(3),INTERVAL 10 SECOND) WHERE id=? AND posted=0", f.ID)); e != nil {
		return f, false, e
	}
	return f, true, tx.Commit()
}
func (s Store) AckContribution(ctx context.Context, id uint64) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	return One(s.DB.ExecContext(ctx, "UPDATE order_contribution_fact SET posted=1 WHERE id=? AND posted=0", id))
}
