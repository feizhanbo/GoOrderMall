package infrastructure

import (
	"context"
	"database/sql"
	"math"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
)

// Validate the entire journal in the same snapshot as the stock balance.
func (s Store) InventoryPage(ctx context.Context, after uint64, limit int) ([]api.StockCheck, error) {
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, "SELECT id,version,"+stockFields+" FROM inventory_stock WHERE id>? ORDER BY id LIMIT ?", after, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []api.StockCheck
	for rows.Next() {
		var v api.StockCheck
		if e = rows.Scan(&v.ID, &v.Version, &v.SKU, &v.Warehouse, &v.Total, &v.Available, &v.Reserved, &v.Locked, &v.Sold); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	for i := range out {
		if e = journal(ctx, tx, &out[i]); e != nil {
			return nil, e
		}
	}
	return out, tx.Commit()
}

func journal(ctx context.Context, tx *sql.Tx, v *api.StockCheck) error {
	rows, e := tx.QueryContext(ctx, `SELECT ledger_no,operation_type,quantity_delta,total_before,available_before,reserved_before,locked_before,sold_before,total_after,available_after,reserved_after,locked_after,sold_after FROM inventory_ledger WHERE sku_id=? AND warehouse_code=? ORDER BY id`, v.SKU, v.Warehouse)
	if e != nil {
		return e
	}
	defer rows.Close()
	current := api.Stock{SKU: v.SKU, Warehouse: v.Warehouse}
	for rows.Next() {
		before, after := current, current
		var op string
		var delta int64
		if e = rows.Scan(&v.Ledger, &op, &delta, &before.Total, &before.Available, &before.Reserved, &before.Locked, &before.Sold, &after.Total, &after.Available, &after.Reserved, &after.Locked, &after.Sold); e != nil {
			return e
		}
		if op == domain.Reserve || op == domain.Confirm || op == domain.LockStock || op == domain.SellStock {
			if delta == math.MinInt64 {
				return nil
			}
			delta = -delta
		}
		expected, err := domain.Move(current, op, delta)
		if err != nil || before != current || expected != after {
			return nil
		}
		v.Entries++
		current = after
	}
	if e = rows.Err(); e != nil {
		return e
	}
	v.Valid = domain.Balanced(v.Stock) && current == v.Stock && v.Version == v.Entries
	return nil
}
