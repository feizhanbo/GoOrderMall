package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

type RefundFilter struct {
	UID, Page, Size   uint64
	Order, No, Status string
}

func (s RefundService) Refund(ctx context.Context, uid uint64, no string) (Refund, error) {
	p, e := s.ListRefunds(ctx, RefundFilter{UID: uid, Page: 1, Size: 1, No: no})
	if e != nil {
		return Refund{}, e
	}
	if len(p.Items) == 0 {
		return Refund{}, domain.Fail("RESOURCE_NOT_FOUND")
	}
	return p.Items[0], nil
}
func (s RefundService) ListRefunds(ctx context.Context, f RefundFilter) (contract.Page[Refund], error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	p := contract.Page[Refund]{Items: []Refund{}, Page: f.Page, PageSize: f.Size}
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return p, e
	}
	defer t.Rollback()
	if f.UID != 0 && f.Order != "" {
		var id uint64
		e = t.QueryRowContext(ctx, "SELECT id FROM order_main WHERE order_no=? AND BINARY order_no=? AND user_id=?", f.Order, f.Order, f.UID).Scan(&id)
		if errors.Is(e, sql.ErrNoRows) {
			return p, domain.Fail("RESOURCE_NOT_FOUND")
		}
		if e != nil {
			return p, e
		}
	}
	where := " FROM order_refund r LEFT JOIN refund_review v ON v.refund_no=r.refund_no WHERE 1=1"
	var args []any
	if f.UID != 0 {
		where += " AND r.user_id=?"
		args = append(args, f.UID)
	}
	for k, v := range map[string]string{"order_no": f.Order, "refund_no": f.No, "status": f.Status} {
		if v != "" {
			where += " AND r." + k + "=?"
			args = append(args, v)
		}
	}
	if e = t.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&p.Total); e != nil {
		return p, e
	}
	rows, e := t.QueryContext(ctx, `SELECT r.refund_no,r.order_no,r.payment_no,r.refund_amount,r.points_returned,(r.points_returned>0 AND r.status='SUCCEEDED' AND r.points_posted=0),r.refund_kind,r.status,r.created_at,COALESCE(r.refund_type,''),COALESCE(r.reason,''),COALESCE(r.failure_code,''),r.reapply_until,COALESCE(v.reject_reason_code,''),COALESCE(v.reject_reason,''),COALESCE(v.internal_remark,'')`+where+" ORDER BY r.created_at DESC,r.refund_no DESC LIMIT ? OFFSET ?", append(args, f.Size, (f.Page-1)*f.Size)...)
	if e != nil {
		return p, e
	}
	defer rows.Close()
	idx := map[string]int{}
	for rows.Next() {
		var r Refund
		var until sql.NullTime
		if e = rows.Scan(&r.No, &r.Order, &r.Payment, &r.Amount, &r.Points, &r.Pending, &r.Kind, &r.Status, &r.Created.Time, &r.Type, &r.Reason, &r.Failure, &until, &r.Code, &r.Reject, &r.Remark); e != nil {
			return p, e
		}
		if until.Valid {
			r.Reapply = &contract.Timestamp{Time: until.Time}
		}
		if f.UID != 0 {
			r.Remark = ""
		}
		r.Currency = "CNY"
		idx[r.No] = len(p.Items)
		p.Items = append(p.Items, r)
	}
	if e = rows.Err(); e != nil || len(idx) == 0 {
		return p, e
	}
	names := ""
	args = nil
	for no := range idx {
		names += "?,"
		args = append(args, no)
	}
	lines, e := t.QueryContext(ctx, "SELECT refund_no,order_item_id,quantity,amount FROM order_refund_item WHERE refund_no IN ("+names[:len(names)-1]+") ORDER BY order_item_id", args...)
	if e != nil {
		return p, e
	}
	defer lines.Close()
	for lines.Next() {
		var x domain.RefundLine
		var no string
		if e = lines.Scan(&no, &x.ID, &x.Qty, &x.Amount); e != nil {
			return p, e
		}
		i := idx[no]
		p.Items[i].Items = append(p.Items[i].Items, x)
	}
	return p, lines.Err()
}

type Decision struct {
	Reason string `json:"reason,omitempty"`
	Code   string `json:"reject_reason_code,omitempty"`
	Reject string `json:"reject_reason,omitempty"`
	Remark string `json:"internal_remark,omitempty"`
}

func (s RefundService) Review(ctx context.Context, a audit.RefundActor, no, action string, d Decision) (Refund, int, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var r Refund
	b, e := json.Marshal(d)
	if e != nil {
		return r, 0, e
	}
	hash := sha256.Sum256(b)
	t, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return r, 0, e
	}
	defer t.Rollback()
	var amount, points uint64
	var status, kind string
	e = t.QueryRowContext(ctx, "SELECT status,refund_kind,refund_amount,points_returned FROM order_refund WHERE refund_no=? FOR UPDATE", no).Scan(&status, &kind, &amount, &points)
	if errors.Is(e, sql.ErrNoRows) {
		return r, 0, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e != nil {
		return r, 0, e
	}
	if status != "PENDING_REVIEW" || kind != "USER" {
		var old []byte
		e = t.QueryRowContext(ctx, "SELECT request_digest FROM refund_review WHERE refund_no=? AND reviewer_id=? AND idempotency_key=? AND decision=? FOR UPDATE", no, a.ID, a.Key, action).Scan(&old)
		if errors.Is(e, sql.ErrNoRows) {
			return r, 0, domain.Fail("ORDER_STATUS_CONFLICT")
		}
		if e != nil {
			return r, 0, e
		}
		if !bytes.Equal(old, hash[:]) {
			return r, 0, domain.Fail("IDEMPOTENCY_CONFLICT")
		}
		if e = t.Commit(); e != nil {
			return r, 0, e
		}
		r, e = s.Refund(ctx, 0, no)
		return r, 200, e
	}
	st := 202
	reason := d.Reason
	if action == "reject" {
		st = 200
		reason = d.Reject
		if e = settle(ctx, t, no, "REJECTED", "", a.Trace, time.Time{}); e != nil {
			return r, 0, e
		}
	} else if action == "approve" && amount == 0 && points > 0 {
		if e = settle(ctx, t, no, "SUCCEEDED", "", a.Trace, time.Time{}); e != nil {
			return r, 0, e
		}
	} else if action == "approve" {
		if e = db.One(t.ExecContext(ctx, "UPDATE order_refund SET status='PENDING',next_sync=UTC_TIMESTAMP(3) WHERE refund_no=? AND status='PENDING_REVIEW'", no)); e != nil {
			return r, 0, e
		}
	} else {
		return r, 0, domain.Invalid
	}
	res, e := t.ExecContext(ctx, `INSERT INTO refund_review(refund_no,reviewer_id,decision,reason,reject_reason_code,reject_reason,internal_remark,idempotency_key,request_digest) VALUES(?,?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?,?)`, no, a.ID, action, reason, d.Code, d.Reject, d.Remark, a.Key, hash[:])
	if e = db.One(res, e); e != nil {
		return r, 0, e
	}
	id, e := res.LastInsertId()
	if e != nil {
		return r, 0, e
	}
	payload, e := audit.RefundAudit(a, id, "order", "refund."+action, no, reason, "")
	if e != nil {
		return r, 0, e
	}
	raw, e := json.Marshal(payload)
	if e != nil {
		return r, 0, e
	}
	n, e := db.Number()
	if e != nil {
		return r, 0, e
	}
	ev := event.Envelope{EventID: n[:8] + "-" + n[8:12] + "-4" + n[13:16] + "-8" + n[17:20] + "-" + n[20:], EventType: "AdminOperationRecorded", EventVersion: 1, Producer: "order", AggregateType: payload.TargetType, AggregateID: payload.TargetID, TraceID: a.Trace, OccurredAt: contract.Timestamp{Time: db.Now()}, Payload: raw}
	if _, e = audit.Decode(ev); e != nil {
		return r, 0, e
	}
	w, e := outbox.Bind(t, s.Timeout)
	if e != nil {
		return r, 0, e
	}
	if e = w.Append(ctx, outbox.Record{RoutingKey: "audit.operation.recorded.v1", Envelope: ev}); e != nil {
		return r, 0, e
	}
	if e = t.Commit(); e != nil {
		return r, 0, e
	}
	r, e = s.Refund(ctx, 0, no)
	return r, st, e
}
