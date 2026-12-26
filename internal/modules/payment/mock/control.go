package mock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/shared/contract"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Scenario struct {
	Kind   string `json:"scenario"`
	Reason string `json:"reason"`
	Delay  uint32 `json:"delay_ms,omitempty"`
}
type Result struct {
	No     string `json:"operation_no"`
	Status string `json:"status"`
}
type Actor struct {
	ID             uint64
	Request, Trace string
}

func (c Channel) Trigger(ctx context.Context, a Actor, no, key string, x Scenario) (out Result, fresh bool, err error) {
	if a.ID == 0 || strings.TrimSpace(x.Reason) == "" || utf8.RuneCountInString(x.Reason) > 500 || (x.Kind == "DELAY") != (x.Delay != 0) {
		return out, false, domain.Invalid
	}
	status := "SUCCEEDED"
	switch x.Kind {
	case "FAILURE":
		status = "FAILED"
	case "UNKNOWN":
		status = "UNKNOWN"
	case "DELAY":
		status = "PROCESSING"
	case "SUCCESS", "DUPLICATE", "DOUBLE_CHARGE", "DROP", "OUT_OF_ORDER":
	default:
		return out, false, domain.Invalid
	}
	b, e := json.Marshal(x)
	if e != nil {
		return out, false, e
	}
	hash := sha256.Sum256(b)
	err = c.Within(ctx, func(t *sql.Tx) error {
		var state, env string
		var due sql.NullTime
		e := t.QueryRowContext(ctx, "SELECT status,environment,due_at FROM payment_mock_channel WHERE payment_no=? FOR UPDATE", no).Scan(&state, &env, &due)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.Missing
		}
		if e != nil {
			return e
		}
		if env != c.Env {
			return domain.Missing
		}
		var prior []byte
		e = t.QueryRowContext(ctx, "SELECT operation_no,request_digest FROM payment_mock_operation WHERE payment_no=? AND operator_id=? AND idempotency_key=?", no, a.ID, key).Scan(&out.No, &prior)
		out.Status = "APPLIED"
		if x.Delay > 0 {
			out.Status = "ACCEPTED"
		}
		if e == nil {
			if !bytes.Equal(prior, hash[:]) {
				return domain.Reused
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if domain.Terminal(state) || due.Valid {
			return domain.Conflict
		}
		now := domain.Now()
		var at any
		if x.Delay > 0 {
			at = now.Add(time.Duration(x.Delay) * time.Millisecond)
		}
		out.No, e = domain.Number()
		if e != nil {
			return e
		}
		res, e := t.ExecContext(ctx, "INSERT INTO payment_mock_operation(operation_no,payment_no,operator_id,idempotency_key,request_digest,scenario,delay_ms) VALUES(?,?,?,?,?,?,?)", out.No, no, a.ID, key, hash[:], x.Kind, x.Delay)
		if e = db.One(res, e); e != nil {
			return e
		}
		id, e := res.LastInsertId()
		if e != nil {
			return e
		}
		if e = db.One(t.ExecContext(ctx, "UPDATE payment_mock_channel SET status=?,scenario=?,occurred_at=?,due_at=? WHERE payment_no=?", status, x.Kind, now, at, no)); e != nil {
			return e
		}
		if x.Kind != "DROP" && x.Kind != "UNKNOWN" {
			due := now
			if x.Delay > 0 {
				due = now.Add(time.Duration(x.Delay) * time.Millisecond)
			}
			if e = db.One(t.ExecContext(ctx, "INSERT INTO payment_mock_delivery(operation_no,payment_no,next_at) VALUES(?,?,?)", out.No, no, due)); e != nil {
				return e
			}
		}
		uid := contract.ID(strconv.FormatUint(a.ID, 10))
		target := contract.ID(strconv.FormatInt(id, 10))
		after, e := json.Marshal(map[string]string{"payment_no": no, "scenario": x.Kind})
		if e != nil {
			return e
		}
		payload := audit.Payload{OperatorType: "ADMIN", OperatorID: &uid, Module: "payment", Action: "payment.mock.trigger", TargetType: "MockPaymentOperation", TargetID: target, RequestID: a.Request, Reason: x.Reason, After: after}
		fresh = true
		return c.Emit(ctx, t, "AdminOperationRecorded", "audit.operation.recorded.v1", payload.TargetType, string(target), a.Trace, payload)
	})
	return
}
