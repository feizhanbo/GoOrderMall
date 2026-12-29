package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	"ordersys/internal/shared/contract"
	"time"
)

type RefundService struct {
	db.Store
	Payment pay.Refunds
}
type Refund struct {
	Points   uint64              `json:"points_returned,omitempty"`
	Pending  bool                `json:"points_pending,omitempty"`
	No       string              `json:"refund_no"`
	Order    string              `json:"order_no"`
	Payment  string              `json:"payment_no"`
	Type     string              `json:"refund_type,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Items    []domain.RefundLine `json:"items,omitempty"`
	Amount   uint64              `json:"amount"`
	Currency string              `json:"currency"`
	Kind     string              `json:"refund_kind"`
	Status   string              `json:"status"`
	Created  contract.Timestamp  `json:"created_at"`
	Failure  string              `json:"failure_code,omitempty"`
	Reapply  *contract.Timestamp `json:"reapply_until,omitempty"`
	Code     string              `json:"reject_reason_code,omitempty"`
	Reject   string              `json:"reject_reason,omitempty"`
	Remark   string              `json:"internal_remark,omitempty"`
}

func (s RefundService) Apply(ctx context.Context, uid uint64, no, key, trace string, a domain.Apply) (Refund, int, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var out Refund
	if uid == 0 || key == "" || a.Validate() != nil {
		return out, 0, domain.Invalid
	}
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	var body map[string]any
	body = map[string]any{"reason": a.Reason, "refund_type": a.Type}
	if a.Type == "PARTIAL" {
		// Preserve the original request digest even when a response includes zero cash.
		type requestItem struct {
			ID  uint64 `json:"order_item_id,string"`
			Qty uint64 `json:"quantity"`
		}
		items := make([]requestItem, len(a.Items))
		for idx, v := range a.Items {
			items[idx] = requestItem{v.ID, v.Qty}
		}
		body["items"] = items
	}
	if e := enc.Encode(map[string]any{"path": "/api/v1/orders/" + no + "/refunds", "body": body}); e != nil {
		return out, 0, e
	}
	hash := sha256.Sum256(bytes.TrimSpace(raw.Bytes()))
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return out, 0, e
	}
	defer t.Rollback()
	var id, paid, done, held uint64
	var status, payment string
	var until sql.NullTime
	e = t.QueryRowContext(ctx, `SELECT id,status,paid_amount,refunded_amount,refunding_amount,refund_deadline,COALESCE(winning_payment_no,'') FROM order_main WHERE order_no=? AND BINARY order_no=? AND user_id=? AND order_type IN ('NORMAL','SECKILL') FOR UPDATE`, no, no, uid).Scan(&id, &status, &paid, &done, &held, &until, &payment)
	if errors.Is(e, sql.ErrNoRows) {
		return out, 0, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e != nil {
		return out, 0, e
	}
	var old []byte
	var num string
	e = t.QueryRowContext(ctx, "SELECT refund_no,request_digest FROM order_refund WHERE user_id=? AND idempotency_key=?", uid, key).Scan(&num, &old)
	if e == nil {
		if !bytes.Equal(old, hash[:]) {
			return out, 0, domain.Fail("IDEMPOTENCY_CONFLICT")
		}
		if e = t.Commit(); e != nil {
			return out, 0, e
		}
		out, e = s.Refund(ctx, uid, num)
		return out, 200, e
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return out, 0, e
	}
	if status == "REFUNDING" || held != 0 {
		return out, 0, domain.Fail("REFUND_IN_PROGRESS")
	}
	if (status != "PAID" && status != "PARTIALLY_REFUNDED") || payment == "" || !until.Valid || done > paid {
		return out, 0, domain.Fail("ORDER_STATUS_CONFLICT")
	}
	rows, e := t.QueryContext(ctx, "SELECT id,quantity-refunded_qty-refunding_qty,unit_price,quantity,refunded_qty,points_deduct_amount DIV 100 FROM order_item WHERE order_id=? ORDER BY id FOR UPDATE", id)
	if e != nil {
		return out, 0, e
	}
	alloc := map[uint64]domain.Allocation{}
	var lines []domain.Balance
	for rows.Next() {
		var x domain.Balance
		var al domain.Allocation
		if e = rows.Scan(&x.ID, &x.Qty, &x.Price, &al.Quantity, &al.Returned, &al.Points); e != nil {
			rows.Close()
			return out, 0, e
		}
		alloc[x.ID] = al
		lines = append(lines, x)
	}
	if e = rows.Err(); e != nil {
		return out, 0, e
	}
	items, amount, e := a.PriceAllocated(lines, paid-done, alloc)
	if e != nil {
		return out, 0, e
	}
	num, e = db.Number()
	if e != nil {
		return out, 0, e
	}
	now := db.Now()
	var returned uint64
	for _, x := range items {
		returned += (x.Qty*x.Price - x.Amount) / 100
		if !now.Before(until.Time) {
			if e = useCredit(ctx, t, num, x, now); e != nil {
				return out, 0, e
			}
		}
		if e = db.One(t.ExecContext(ctx, "UPDATE order_item SET refunding_qty=refunding_qty+? WHERE id=? AND order_id=? AND refunded_qty+refunding_qty+?<=quantity", x.Qty, x.ID, id, x.Qty)); e != nil {
			return out, 0, e
		}
		if e = db.One(t.ExecContext(ctx, "INSERT INTO order_refund_item(refund_no,order_item_id,quantity,unit_price,amount) VALUES(?,?,?,?,?)", num, x.ID, x.Qty, x.Price, x.Amount)); e != nil {
			return out, 0, e
		}
	}
	e = db.One(t.ExecContext(ctx, `INSERT INTO order_refund(refund_no,user_id,order_no,payment_no,refund_kind,refund_type,reason,status,refund_amount,points_returned,request_digest,idempotency_key,created_at) VALUES(?,?,?,?,'USER',?,?,'PENDING_REVIEW',?,?,?,?,?)`, num, uid, no, payment, a.Type, a.Reason, amount, returned, hash[:], key, now))
	if e != nil {
		var dupe *mysql.MySQLError
		if errors.As(e, &dupe) && dupe.Number == 1062 {
			e = domain.Fail("IDEMPOTENCY_CONFLICT")
		}
		return out, 0, e
	}
	if e = db.One(t.ExecContext(ctx, "UPDATE order_main SET refunding_amount=?,status='REFUNDING',version=version+1 WHERE id=? AND status=? AND refunding_amount=0 AND refunded_amount+?<=paid_amount", amount, id, status, amount)); e != nil {
		return out, 0, e
	}
	if e = refundLog(ctx, t, id, status, "REFUNDING", trace, num); e != nil {
		return out, 0, e
	}
	if e = t.Commit(); e != nil {
		return out, 0, e
	}
	out, e = s.Refund(ctx, uid, num)
	return out, 202, e
}
func refundLog(ctx context.Context, t *sql.Tx, id uint64, from, to, trace, no string) error {
	return db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,reason,trace_id) VALUES(?,?,?,'SYSTEM',?,?)", id, from, to, no, trace))
}

// Spend the earliest expiring credit first and retain the source of each unit.
func useCredit(ctx context.Context, t *sql.Tx, num string, x domain.RefundLine, now time.Time) error {
	for x.Qty > 0 {
		var src string
		var n uint64
		e := t.QueryRowContext(ctx, `SELECT i.refund_no,i.extension_qty FROM order_refund_item i JOIN order_refund r ON r.refund_no=i.refund_no WHERE i.order_item_id=? AND r.status='FAILED' AND r.reapply_until>? AND i.extension_qty>0 ORDER BY r.reapply_until,i.refund_no LIMIT 1 FOR UPDATE`, x.ID, now).Scan(&src, &n)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.Fail("REFUND_EXPIRED")
		}
		if e != nil {
			return e
		}
		if n > x.Qty {
			n = x.Qty
		}
		if e = db.One(t.ExecContext(ctx, "UPDATE order_refund_item SET extension_qty=extension_qty-? WHERE refund_no=? AND order_item_id=? AND extension_qty>=?", n, src, x.ID, n)); e != nil {
			return e
		}
		if e = db.One(t.ExecContext(ctx, "INSERT INTO order_refund_credit VALUES(?,?,?,?)", num, src, x.ID, n)); e != nil {
			return e
		}
		x.Qty -= n
	}
	return nil
}
