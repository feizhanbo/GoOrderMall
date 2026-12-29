package infrastructure

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/domain"
	"ordersys/internal/shared/contract"
	"time"
)

const columns = "id,user_id,order_no,status,created_at,closed_at,COALESCE((SELECT r.status FROM order_refund r WHERE r.order_no=order_main.order_no AND (r.refund_kind='USER' OR order_main.status IN ('CLOSING','CLOSED')) ORDER BY r.created_at DESC,r.refund_no DESC LIMIT 1),IF(EXISTS(SELECT 1 FROM order_payment_exception x WHERE x.order_no=order_main.order_no AND x.status='REFUND_CREATED' AND order_main.status IN ('CLOSING','CLOSED')),'PENDING','')),payment_deadline,paid_at,refund_deadline,COALESCE(create_failure_code,''),goods_amount,payable_amount,points_used,points_deduct_amount,COALESCE(point_freeze_no,''),(paid_amount>0 AND points_used>0 AND points_consumed=0),currency_code,order_type,paid_amount,refunded_amount,refunding_amount"

type Record struct {
	Freeze string
	domain.Summary
	ID, UID uint64
}
type scanner interface{ Scan(...any) error }

func scan(row scanner, extras ...any) (Record, error) {
	var m Record
	var closed, at, paid, refund sql.NullTime
	args := []any{&m.ID, &m.UID, &m.No, &m.Status, &m.Created.Time, &closed, &m.RefundStatus, &at, &paid, &refund, &m.Failure, &m.Goods, &m.Payable, &m.Used, &m.Points, &m.Freeze, &m.Pending, &m.Currency, &m.Type, &m.Paid, &m.Refunded, &m.Refunding}
	e := row.Scan(append(args, extras...)...)
	if closed.Valid {
		m.Closed = &contract.Timestamp{Time: closed.Time}
	}
	if paid.Valid {
		m.PaidAt = &contract.Timestamp{Time: paid.Time}
	}
	if refund.Valid {
		m.RefundDeadline = &contract.Timestamp{Time: refund.Time}
	}
	if at.Valid {
		m.Deadline = &contract.Timestamp{Time: at.Time}
	}
	return m, e
}
func (s Store) Replay(ctx context.Context, uid uint64, key string, d []byte) (domain.Summary, error) {
	var old []byte
	m, e := scan(s.DB.QueryRowContext(ctx, "SELECT "+columns+",request_digest FROM order_main WHERE user_id=? AND idempotency_key=?", uid, key), &old)
	if e == nil && !bytes.Equal(d, old) {
		return domain.Summary{}, domain.Fail("IDEMPOTENCY_CONFLICT")
	}
	return m.Summary, e
}
func (s Store) Load(ctx context.Context, no string) (Record, []domain.Snapshot, error) {
	m, e := scan(s.DB.QueryRowContext(ctx, "SELECT "+columns+" FROM order_main WHERE order_no=?", no))
	if e != nil {
		return m, nil, e
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT sku_id,quantity,COALESCE(source_item_id,0),COALESCE(source_version,0) FROM order_item WHERE order_id=? ORDER BY sku_id", m.ID)
	if e != nil {
		return m, nil, e
	}
	defer rows.Close()
	var items []domain.Snapshot
	for rows.Next() {
		var x domain.Snapshot
		if e = rows.Scan(&x.SKU, &x.Quantity, &x.CartID, &x.Version); e != nil {
			return m, nil, e
		}
		items = append(items, x)
	}
	if e = rows.Err(); e != nil {
		return m, nil, e
	}
	if len(items) == 0 {
		return m, nil, errors.New("missing order lines")
	}
	return m, items, nil
}
func (s Store) Detail(ctx context.Context, uid uint64, no string, state bool) (any, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var raw []byte
	m, e := scan(s.DB.QueryRowContext(ctx, "SELECT "+columns+",address_snapshot FROM order_main WHERE user_id=? AND order_no=? AND BINARY order_no=?", uid, no, no), &raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e != nil {
		return nil, e
	}
	if state {
		return m.State, nil
	}
	d := domain.Detail{Summary: m.Summary}
	if e = json.Unmarshal(raw, &d.Address); e != nil {
		return nil, e
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT id,sku_id,quantity,unit_price,goods_amount,product_name_snapshot,sku_name_snapshot,image_snapshot,refunded_qty,refunding_qty FROM order_item WHERE order_id=? ORDER BY sku_id", m.ID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var x domain.Item
		if e = rows.Scan(&x.ID, &x.SKU, &x.Quantity, &x.Price, &x.Goods, &x.Product, &x.Name, &x.Image, &x.Refunded, &x.Refunding); e != nil {
			return nil, e
		}
		d.Items = append(d.Items, x)
	}
	return d, rows.Err()
}
func (s Store) List(ctx context.Context, uid uint64, f domain.Filter) (any, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	p := contract.Page[domain.Summary]{Page: f.Page, PageSize: f.Size, Items: []domain.Summary{}}
	where := " FROM order_main WHERE user_id=? AND order_type IN ('NORMAL','SECKILL')"
	args := []any{uid}
	if f.Type != "" {
		where += " AND order_type=?"
		args = append(args, f.Type)
	}
	if f.Status != "" {
		where += " AND status=?"
		args = append(args, f.Status)
	}
	for i, x := range []string{f.From, f.To} {
		if x != "" {
			at, e := time.Parse(time.RFC3339Nano, x)
			if e != nil {
				return nil, domain.Invalid
			}
			where += []string{" AND created_at>=?", " AND created_at<?"}[i]
			args = append(args, at.UTC())
		}
	}
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = tx.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&p.Total); e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT "+columns+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", append(args, f.Size, (f.Page-1)*f.Size)...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		m, e := scan(rows)
		if e != nil {
			return nil, e
		}
		p.Items = append(p.Items, m.Summary)
	}
	return p, rows.Err()
}
