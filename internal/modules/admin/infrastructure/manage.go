package infrastructure

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"ordersys/internal/modules/admin/domain"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

func (t *transaction) Guard() error {
	var r string
	return storage(t.tx.QueryRowContext(t.ctx, "SELECT role_code FROM admin_role WHERE role_code='SUPER_ADMIN' FOR UPDATE").Scan(&r))
}
func (t *transaction) Count() (int, error) {
	var n int
	e := t.tx.QueryRowContext(t.ctx, "SELECT COUNT(*) FROM admin_account").Scan(&n)
	return n, storage(e)
}
func (t *transaction) SuperCount() (int, error) {
	var n int
	e := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM admin_account a JOIN admin_account_role r ON a.id=r.admin_id WHERE r.role_code='SUPER_ADMIN' AND a.status='NORMAL' AND a.deleted_at IS NULL`).Scan(&n)
	return n, storage(e)
}
func (t *transaction) Create(name, hash string) (domain.Admin, error) {
	r, e := t.tx.ExecContext(t.ctx, "INSERT INTO admin_account(username,password_hash) VALUES(?,?)", name, hash)
	if e != nil {
		return domain.Admin{}, storage(e)
	}
	if e = one(r, nil); e != nil {
		return domain.Admin{}, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return domain.Admin{}, storage(e)
	}
	return t.User(uint64(id))
}
func (t *transaction) Roles(id uint64, roles []string) error {
	r, e := t.tx.ExecContext(t.ctx, "DELETE FROM admin_account_role WHERE admin_id=?", id)
	if e != nil {
		return storage(e)
	}
	if _, e = r.RowsAffected(); e != nil {
		return storage(e)
	}
	for _, role := range roles {
		if e = one(t.tx.ExecContext(t.ctx, "INSERT INTO admin_account_role(admin_id,role_code) VALUES(?,?)", id, role)); e != nil {
			return e
		}
	}
	return nil
}
func (t *transaction) Audit(action string, actor *uint64, after domain.Admin, before *domain.Admin, reason string, requestID string, now time.Time) error {
	snapshot := func(u domain.Admin) interface{} {
		return map[string]interface{}{"roles": u.Roles, "account_status": u.Status}
	}
	var previous interface{}
	if before != nil {
		previous = snapshot(*before)
	}
	var operator interface{}
	kind := "BOOTSTRAP"
	if actor != nil {
		kind = "ADMIN"
		operator = fmt.Sprint(*actor)
	}
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return storage(e)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	payload, e := json.Marshal(map[string]interface{}{"operator_type": kind, "operator_id": operator, "module": "admin", "action": action, "target_type": "Admin", "target_id": fmt.Sprint(after.ID), "reason": reason, "request_id": requestID, "before_data": previous, "after_data": snapshot(after)})
	if e != nil {
		return storage(e)
	}
	envelope := event.Envelope{EventID: id, EventType: "AdminOperationRecorded", EventVersion: 1, OccurredAt: contract.Timestamp{Time: now}, Producer: "admin", AggregateType: "Admin", AggregateID: contract.ID(fmt.Sprint(after.ID)), Payload: payload}
	if _, e := audit.Decode(envelope); e != nil {
		return storage(e)
	}
	writer, e := outbox.Bind(t.tx, 5*time.Second)
	if e != nil {
		return storage(e)
	}
	return storage(writer.Append(t.ctx, outbox.Record{Envelope: envelope, RoutingKey: "audit.operation.recorded.v1"}))
}
func (t *transaction) Status(id uint64, status string, now time.Time) error {
	if e := changed(t.tx.ExecContext(t.ctx, "UPDATE admin_account SET status=? WHERE id=?", status, id)); e != nil {
		return e
	}
	if status != "NORMAL" {
		r, e := t.tx.ExecContext(t.ctx, "UPDATE admin_session SET revoked_at=?,revoke_reason='ACCOUNT_STATUS',updated_at=? WHERE admin_id=? AND revoked_at IS NULL", now, now, id)
		if e != nil {
			return storage(e)
		}
		_, e = r.RowsAffected()
		return storage(e)
	}
	return nil
}
