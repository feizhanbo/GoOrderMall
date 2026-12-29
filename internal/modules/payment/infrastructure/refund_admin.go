package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/payment/domain"
)

type RefundOperation struct {
	No     string `json:"operation_no"`
	Status string `json:"status"`
}
type RefundCommand struct {
	Reason   string `json:"reason"`
	Scenario string `json:"scenario,omitempty"`
	Delay    uint32 `json:"delay_ms,omitempty"`
}

func (s Store) Operation(ctx context.Context, t *sql.Tx, a audit.RefundActor, no, action string, x RefundCommand) (RefundOperation, bool, error) {
	var op RefundOperation
	b, e := json.Marshal(x)
	if e != nil {
		return op, false, e
	}
	hash := sha256.Sum256(b)
	var old []byte
	e = t.QueryRowContext(ctx, "SELECT operation_no,request_digest,result FROM payment_refund_operation WHERE operator_id=? AND action=? AND refund_no=? AND idempotency_key=?", a.ID, action, no, a.Key).Scan(&op.No, &old, &op.Status)
	if e == nil {
		if !bytes.Equal(old, hash[:]) {
			return op, false, domain.Reused
		}
		return op, false, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return op, false, e
	}
	op.No, e = domain.Number()
	if e != nil {
		return op, false, e
	}
	op.Status = "ACCEPTED"
	r, e := t.ExecContext(ctx, "INSERT INTO payment_refund_operation(operation_no,refund_no,operator_id,action,reason,idempotency_key,request_digest,result) VALUES(?,?,?,?,?,?,?,?)", op.No, no, a.ID, action, x.Reason, a.Key, hash[:], op.Status)
	if e = One(r, e); e != nil {
		return op, false, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return op, false, e
	}
	payload, e := audit.RefundAudit(a, id, "payment", "refund."+action, no, x.Reason, x.Scenario)
	if e != nil {
		return op, false, e
	}
	return op, true, s.Emit(ctx, t, "AdminOperationRecorded", "audit.operation.recorded.v1", payload.TargetType, string(payload.TargetID), a.Trace, payload)
}
func (w RefundWorker) Manual(ctx context.Context, a audit.RefundActor, no, action, reason string) (bool, error) {
	ctx, c := context.WithTimeout(ctx, w.Timeout)
	defer c()
	var request string
	e := w.DB.QueryRowContext(ctx, "SELECT COALESCE(active_request,'') FROM payment_refund WHERE refund_no=? AND BINARY refund_no=?", no, no).Scan(&request)
	if errors.Is(e, sql.ErrNoRows) {
		return false, domain.Missing
	}
	if e != nil {
		return false, e
	}
	if request == "" {
		return false, domain.Conflict
	}
	fact, err := w.Provider.Lookup(ctx, request)
	var fresh, alert bool
	e = w.Within(ctx, func(t *sql.Tx) error {
		r, e := w.lockedRefund(ctx, t, no)
		if e != nil {
			return e
		}
		_, fresh, e = w.Operation(ctx, t, a, no, action, RefundCommand{Reason: reason})
		if e != nil || !fresh {
			return e
		}
		if errors.Is(err, domain.Missing) {
			return domain.Conflict
		}
		if err != nil {
			return err
		}
		if r.Request != request || fact.Request != request || fact.No != no || fact.Amount != r.Amount {
			return domain.Conflict
		}
		switch action {
		case "query":
			if r.Status == "SUCCEEDED" || r.Status == "FAILED" || r.Status == "PENDING" {
				if domain.Terminal(fact.Status) && r.Status != fact.Status && r.Status != "PENDING" {
					return domain.Conflict
				}
				return nil
			}
			alert, e = w.applyRefund(ctx, t, r, fact)
			return e
		case "retry":
			if r.Kind != "SYSTEM" || r.Status != "FAILED" || !r.Manual.Valid || fact.Status != "FAILED" || !fact.Resolved {
				return domain.Conflict
			}
			return w.attempt(ctx, t, &r, "MANUAL")
		}
		return domain.Invalid
	})
	if e == nil && alert && w.Log != nil {
		w.Log.Log("error", "refund requires manual investigation", map[string]any{"refund_no": no, "request_id": a.Request})
	}
	return fresh, e
}
