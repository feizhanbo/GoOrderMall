package infrastructure

import (
	"database/sql"
	"errors"
	"github.com/jmoiron/sqlx"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/shared/contract"
)

func (t Tx) page(total *uint64, columns, from, order string, f api.Filter, args []any) (*sql.Rows, error) {
	if e := t.QueryRowContext(t.Ctx, "SELECT COUNT(*) "+from, args...).Scan(total); e != nil {
		return nil, e
	}
	return t.QueryContext(t.Ctx, "SELECT "+columns+" "+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, f.PageSize, (f.Page-1)*f.PageSize)...)
}
func (t Tx) Stocks(f api.Filter) (contract.Page[api.Stock], error) {
	p := contract.Page[api.Stock]{Items: []api.Stock{}, Page: f.Page, PageSize: f.PageSize}
	from := "FROM inventory_stock WHERE warehouse_code='DEFAULT'"
	var args []any
	if f.SKU != 0 {
		from += " AND sku_id=?"
		args = append(args, f.SKU)
	}
	r, e := t.page(&p.Total, stockFields+",version", from, "sku_id", f, args)
	if e != nil {
		return p, e
	}
	defer r.Close()
	for r.Next() {
		v, _, err := scanStock(r)
		if err != nil {
			return p, err
		}
		p.Items = append(p.Items, v)
	}
	return p, r.Err()
}
func (t Tx) Reservations(f api.Filter) (contract.Page[api.Reservation], error) {
	p := contract.Page[api.Reservation]{Items: []api.Reservation{}, Page: f.Page, PageSize: f.PageSize}
	from := "FROM inventory_reservation WHERE biz_type='NORMAL'"
	var args []any
	if f.Order != "" {
		from += " AND biz_no=?"
		args = append(args, f.Order)
	}
	r, e := t.page(&p.Total, "id,reservation_no,biz_no,status", from, "id DESC", f, args)
	if e != nil {
		return p, e
	}
	defer r.Close()
	var ids []uint64
	for r.Next() {
		var v api.Reservation
		var id uint64
		if e = r.Scan(&id, &v.No, &v.BizNo, &v.Status); e != nil {
			return p, e
		}
		ids = append(ids, id)
		p.Items = append(p.Items, v)
	}
	if e = r.Err(); e != nil {
		return p, e
	}
	if len(ids) == 0 {
		return p, nil
	}
	indices := make(map[uint64]int, len(ids))
	for i, id := range ids {
		indices[id] = i
	}
	q, values, e := sqlx.In(`SELECT reservation_id,sku_id,warehouse_code,quantity
 FROM inventory_reservation_item WHERE reservation_id IN (?)
 ORDER BY reservation_id,sku_id,warehouse_code`, ids)
	if e != nil {
		return p, e
	}
	lines, e := t.QueryContext(t.Ctx, q, values...)
	if e != nil {
		return p, e
	}
	defer lines.Close()
	for lines.Next() {
		var id uint64
		var line api.Line
		if e = lines.Scan(&id, &line.SKU, &line.Warehouse, &line.Quantity); e != nil {
			return p, e
		}
		i, ok := indices[id]
		if !ok || line.Warehouse != api.DefaultWarehouse {
			return p, api.ErrInvalid
		}
		p.Items[i].Items = append(p.Items[i].Items, line)
	}
	if e = lines.Err(); e != nil {
		return p, e
	}
	for _, v := range p.Items {
		if len(v.Items) == 0 {
			return p, errors.New("empty reservation")
		}
	}
	return p, nil
}
