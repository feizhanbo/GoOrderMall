package infrastructure

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/domain"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"time"
)

type Store struct {
	DB      *sql.DB
	Timeout time.Duration
}

func Number() (string, error) {
	var b [16]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}
func Now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }
func One(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("unexpected order affected rows")
	}
	return nil
}
func (s Store) Check(ctx context.Context) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	for _, q := range []string{"SELECT request_digest FROM order_cancel_key", "SELECT quote_id,items_snapshot FROM order_quote", "SELECT " + columns + " FROM order_main", "SELECT source_version FROM order_item", "SELECT to_status FROM order_status_log", "SELECT task_key FROM worker_tasks", "SELECT event_id FROM outbox_events"} {
		r, e := s.DB.QueryContext(ctx, q+" LIMIT 0")
		if e != nil {
			return e
		}
		if e = r.Close(); e != nil {
			return e
		}
	}
	return nil
}
func (s Store) Issue(ctx context.Context, uid uint64, r domain.Request, items []domain.Snapshot, q domain.Quote) (domain.Quote, error) {
	b, e := json.Marshal(items)
	if e != nil {
		return q, e
	}
	id, e := Number()
	if e != nil {
		return q, e
	}
	now := Now()
	q.ID = id
	q.Expires.Time = now.Add(15 * time.Minute)
	source := "DIRECT"
	if r.Cart != nil {
		source = "CART"
	}
	return q, One(s.DB.ExecContext(ctx, "INSERT INTO order_quote(quote_id,user_id,address_id,source,items_snapshot,goods_amount,issued_at,expires_at,points_used) VALUES(?,?,?,?,?,?,?,?,?)", id, uid, r.Address, source, b, q.Goods, now, q.Expires.Time, r.Points))
}
func (s Store) Enqueue(ctx context.Context, t *sql.Tx, kind, no, trace string, at time.Time) error {
	w, e := tasks.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	id, e := Number()
	if e != nil {
		return e
	}
	_, _, e = w.Enqueue(ctx, tasks.Request{No: id, Key: kind + ":" + no, Type: kind, BizKey: no, TraceID: trace, Payload: json.RawMessage("{}"), NextRunAt: at, MaxAttempts: 100})
	return e
}

const Recover = "order.create.recover"
const Cleanup = "order.cart.cleanup"

func (s Store) Anchor(ctx context.Context, uid uint64, key, trace string, digest []byte, r domain.Request, items []domain.Snapshot, addr domain.Address, q domain.Quote) (domain.Summary, error) {
	var m domain.Summary
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return m, e
	}
	defer t.Rollback()
	var b []byte
	var address uint64
	var expires time.Time
	var requested uint64
	e = t.QueryRowContext(ctx, "SELECT address_id,points_used,items_snapshot,expires_at FROM order_quote WHERE user_id=? AND quote_id=? FOR UPDATE", uid, r.Quote).Scan(&address, &requested, &b, &expires)
	if errors.Is(e, sql.ErrNoRows) {
		return m, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e != nil {
		return m, e
	}
	var used int
	if e = t.QueryRowContext(ctx, "SELECT COUNT(*) FROM order_main WHERE quote_id=?", r.Quote).Scan(&used); e != nil {
		return m, e
	}
	if used > 0 {
		return m, domain.Fail("QUOTE_USED")
	}
	if !Now().Before(expires) {
		return m, domain.Fail("QUOTE_EXPIRED")
	}
	if requested != r.Points || address != r.Address {
		return m, domain.Fail("QUOTE_MISMATCH")
	}
	var old []domain.Snapshot
	if e = json.Unmarshal(b, &old); e != nil {
		return m, e
	}
	if e = domain.Compare(old, items); e != nil {
		return m, e
	}
	no, e := Number()
	if e != nil {
		return m, e
	}
	raw, e := json.Marshal(addr)
	if e != nil {
		return m, e
	}
	m = domain.Summary{Type: "NORMAL", Amount: q.Amount, State: domain.State{No: no, Status: "CREATING", Created: contract.Timestamp{Time: Now()}}}
	res, e := t.ExecContext(ctx, `INSERT INTO order_main(order_no,user_id,order_type,quote_id,request_digest,remark,status,idempotency_key,address_snapshot,goods_amount,payable_amount,points_used,points_deduct_amount,created_at)
 VALUES(?,?,'NORMAL',?,?,?,'CREATING',?,?,?,?,?,?,?)`, no, uid, r.Quote, digest, r.Remark, key, raw, q.Goods, q.Payable, q.Used, q.Points, m.Created.Time)
	if e = One(res, e); e != nil {
		return m, e
	}
	id, e := res.LastInsertId()
	if e != nil {
		return m, e
	}
	for _, x := range items {
		var source, version any
		if x.CartID != 0 {
			source = x.CartID
			version = x.Version
		}
		if e = One(t.ExecContext(ctx, `INSERT INTO order_item(order_id,spu_id,sku_id,spu_no,sku_no,product_name_snapshot,sku_name_snapshot,image_snapshot,unit_price,quantity,source_item_id,source_version,goods_amount,payable_amount,points_deduct_amount)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, x.Product, x.SKU, x.SPUNo, x.SKUNo, x.ProductName, x.SKUName, x.Image, x.Price, x.Quantity, source, version, x.Goods, x.Goods-x.Deduction, x.Deduction)); e != nil {
			return m, e
		}
	}
	if e = One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,to_status,operator_type,operator_id,trace_id) VALUES(?,'CREATING','USER',?,?)", id, uid, trace)); e != nil {
		return m, e
	}
	if e = s.Enqueue(ctx, t, Recover, no, trace, Now().Add(s.Timeout)); e != nil {
		return m, e
	}
	return m, t.Commit()
}
