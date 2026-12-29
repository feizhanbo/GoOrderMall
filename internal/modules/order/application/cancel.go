package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
)

const closeTask = "order.close"

func (s Recovery) Cancel(ctx context.Context, uid uint64, no, key, reason, trace string) (domain.State, int, error) {
	if uid == 0 || key == "" {
		return domain.State{}, 0, domain.Invalid
	}
	return s.requestClose(ctx, uid, no, key, reason, trace)
}
func (s Recovery) requestClose(ctx context.Context, uid uint64, no, key, reason, trace string) (domain.State, int, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var state domain.State
	t, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return state, 0, e
	}
	defer t.Rollback()
	var id, owner uint64
	var deadline sql.NullTime
	var res string
	e = t.QueryRowContext(ctx, `SELECT id,user_id,status,created_at,payment_deadline,COALESCE(reservation_no,'') FROM order_main WHERE order_no=? AND BINARY order_no=? AND order_type IN ('NORMAL','SECKILL') FOR UPDATE`, no, no).Scan(&id, &owner, &state.Status, &state.Created.Time, &deadline, &res)
	if errors.Is(e, sql.ErrNoRows) || e == nil && uid != 0 && uid != owner {
		return state, 0, domain.Fail("RESOURCE_NOT_FOUND")
	}
	if e != nil {
		return state, 0, e
	}
	why, actor := "TIMEOUT", "SYSTEM"
	var operator any
	if uid != 0 {
		why, actor, operator = "USER_CANCEL", "USER", uid
		body := map[string]string{}
		if reason != "" {
			body["reason"] = reason
		}
		var raw bytes.Buffer
		encoder := json.NewEncoder(&raw)
		encoder.SetEscapeHTML(false)
		if e = encoder.Encode(map[string]any{"path": "/api/v1/orders/" + no + "/cancel", "body": body}); e != nil {
			return state, 0, e
		}
		sum := sha256.Sum256(bytes.TrimSuffix(raw.Bytes(), []byte{10}))
		r, e := t.ExecContext(ctx, "INSERT INTO order_cancel_key(user_id,idempotency_key,order_no,request_digest) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE user_id=user_id", uid, key, no, sum[:])
		if e != nil {
			return state, 0, e
		}
		n, e := r.RowsAffected()
		if e != nil {
			return state, 0, e
		}
		if n == 0 {
			var old []byte
			if e = t.QueryRowContext(ctx, "SELECT request_digest FROM order_cancel_key WHERE user_id=? AND order_no=? AND idempotency_key=?", uid, no, key).Scan(&old); e != nil {
				return state, 0, e
			}
			if !bytes.Equal(old, sum[:]) {
				return state, 0, domain.Fail("IDEMPOTENCY_CONFLICT")
			}
			if e = t.Commit(); e != nil {
				return state, 0, e
			}
			v, e := s.Detail(ctx, uid, no, true)
			if e != nil {
				return state, 0, e
			}
			return v.(domain.State), 200, nil
		}
	} else if state.Status != "PENDING_PAYMENT" || !domain.Due(db.Now(), deadline.Time) {
		return state, 0, nil
	}
	if state.Status != "PENDING_PAYMENT" {
		return state, 0, domain.Fail("ORDER_STATUS_CONFLICT")
	}
	if !deadline.Valid || res == "" {
		return state, 0, domain.ErrUncertain
	}
	if e = db.One(t.ExecContext(ctx, "UPDATE order_main SET status='CLOSING',close_reason=?,version=version+1 WHERE id=? AND status='PENDING_PAYMENT' AND release_phase='NONE'", why, id)); e != nil {
		return state, 0, e
	}
	if e = db.One(t.ExecContext(ctx, "INSERT INTO order_status_log(order_id,from_status,to_status,operator_type,operator_id,trace_id,reason) VALUES(?,'PENDING_PAYMENT','CLOSING',?,?,?,?)", id, actor, operator, trace, reason)); e != nil {
		return state, 0, e
	}
	if e = s.Enqueue(ctx, t, closeTask, no, trace, db.Now()); e != nil {
		return state, 0, e
	}
	if e = s.emitClose(ctx, t, no, owner, res, why, trace, nil); e != nil {
		return state, 0, e
	}
	state.No = no
	state.Status = "CLOSING"
	state.Deadline = &contract.Timestamp{Time: deadline.Time}
	return state, 202, t.Commit()
}

func (s Recovery) emitClose(ctx context.Context, t *sql.Tx, no string, uid uint64, res, why, trace string, at *contract.Timestamp) error {
	kind, route := "OrderCloseRequested", "order.close.requested.v1"
	payload := map[string]any{"order_no": no, "user_id": strconv.FormatUint(uid, 10), "currency": "CNY", "reservation_no": res, "close_reason": why}
	if at != nil {
		kind, route = "OrderClosed", "order.closed.v1"
		payload["closed_at"] = at
	}
	b, e := json.Marshal(payload)
	if e != nil {
		return e
	}
	id, e := db.Number()
	if e != nil {
		return e
	}
	w, e := outbox.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	return w.Append(ctx, outbox.Record{RoutingKey: route, Envelope: event.Envelope{EventID: id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-8" + id[17:20] + "-" + id[20:], EventType: kind, EventVersion: 1, Producer: "order", AggregateType: "Order", AggregateID: contract.ID(no), TraceID: trace, OccurredAt: contract.Timestamp{Time: db.Now()}, Payload: b}})
}
