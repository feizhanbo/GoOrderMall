package infrastructure

import (
	"context"
	"encoding/json"
	"math"
	"ordersys/internal/modules/order/api"
	"ordersys/internal/modules/order/domain"
	"strings"
)

// AnchorSeckill stores only values captured at admission. The unique link
// fences concurrent creators before any remote reservation can be made.
func (s Store) AnchorSeckill(ctx context.Context, c api.CreateOrderCommand, trace string) (string, error) {
	m, err := s.InsertSeckill(ctx, c, trace)
	return m.No, err
}

// InsertSeckill returns the committed identity for initial completion.
// Recovery still reloads the original rows on any ambiguous result.
func (s Store) InsertSeckill(ctx context.Context, c api.CreateOrderCommand, trace string) (Record, error) {
	if c.Request == "" || len(c.Request) > 64 || trace == "" || c.User == 0 || c.Session == 0 || c.Version == 0 || c.SKU == 0 || c.Item.SKU != c.SKU || c.Item.Product == 0 || c.Item.Name == "" || c.Item.ProductName == "" || c.Item.Attributes == nil || c.Accepted.IsZero() || c.Address.ID == "" || c.Address.RecipientName == "" || c.Address.Phone == "" || c.Currency != "CNY" || c.Price == 0 || c.Quantity == 0 || c.Quantity > 999 || c.Price > math.MaxUint64/c.Quantity {
		return Record{}, api.ErrRequestConflict
	}
	digest, e := c.Digest()
	if e != nil {
		return Record{}, e
	}
	snapshot, e := json.Marshal(c)
	if e != nil {
		return Record{}, e
	}
	a := c.Address
	address, e := json.Marshal(domain.Address{ID: a.ID, Recipient: a.RecipientName, Phone: a.Phone, Address: strings.Join([]string{a.Province, a.City, a.District, a.Detail}, " ")})
	if e != nil {
		return Record{}, e
	}
	no, e := Number()
	if e != nil {
		return Record{}, e
	}
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return Record{}, e
	}
	defer t.Rollback()
	amount := c.Price * c.Quantity
	at := Now()
	res, e := t.ExecContext(ctx, `INSERT INTO order_main(order_no,user_id,order_type,request_digest,status,idempotency_key,address_snapshot,goods_amount,payable_amount,created_at)
 VALUES(?,?,'SECKILL',?,'CREATING',?,?,?,?,?)`, no, c.User, digest[:], "seckill:"+c.Request, address, amount, amount, at)
	if e = One(res, e); e != nil {
		return Record{}, e
	}
	id, e := res.LastInsertId()
	if e != nil {
		return Record{}, e
	}
	if e = One(t.ExecContext(ctx, `INSERT INTO order_seckill_link(request_no,order_no,session_id,session_version,accepted_at,command_digest,command_snapshot)
 VALUES(?,?,?,?,?,?,?)`, c.Request, no, c.Session, c.Version, c.Accepted.Time, digest[:], snapshot)); e != nil {
		return Record{}, e
	}
	if e = One(t.ExecContext(ctx, `INSERT INTO order_item(order_id,spu_id,sku_id,spu_no,sku_no,product_name_snapshot,sku_name_snapshot,unit_price,quantity,goods_amount,payable_amount)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, c.Item.Product, c.SKU, nil, nil, c.Item.ProductName, c.Item.Name, c.Price, c.Quantity, amount, amount)); e != nil {
		return Record{}, e
	}
	if e = One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,to_status,operator_type,operator_id,trace_id) VALUES(?,'CREATING','USER',?,?)", id, c.User, trace)); e != nil {
		return Record{}, e
	}
	if e = s.Enqueue(ctx, t, Recover, no, trace, at.Add(s.Timeout)); e != nil {
		return Record{}, e
	}
	if e = t.Commit(); e != nil {
		return Record{}, e
	}
	m := Record{ID: uint64(id), UID: c.User}
	m.No, m.Type, m.Status, m.Payable = no, "SECKILL", "CREATING", amount
	return m, nil
}
