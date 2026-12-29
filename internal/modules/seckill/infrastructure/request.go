package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/seckill/api"
	"time"
)

func (t Tx) Request(no string, uid, sid uint64, key string, lock bool) (r api.Request, e error) {
	return readRequest(t.Ctx, t.Tx, no, uid, sid, key, lock)
}
func (s Store) Lookup(ctx context.Context, no string, uid, sid uint64, key string) (api.Request, error) {
	return readRequest(ctx, s.DB, no, uid, sid, key, false)
}
func readRequest(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, no string, uid, sid uint64, key string, lock bool) (r api.Request, e error) {
	q := `SELECT request_no,user_id,session_id,sku_id,quantity,address_id,session_version,epoch,unit_price,request_digest,snapshot_digest,event_id,trace_id,created_at,updated_at,status,COALESCE(failure_code,''),COALESCE(order_no,'') FROM seckill_request WHERE `
	args := []any{no}
	if no == "" {
		q += "user_id=? AND session_id=? AND request_key=?"
		args = []any{uid, sid, key}
	} else {
		q += "request_no=?"
		if uid != 0 {
			q += " AND user_id=?"
			args = append(args, uid)
		}
	}
	if lock {
		q += " FOR UPDATE"
	}
	e = db.QueryRowContext(ctx, q, args...).Scan(&r.No, &r.User, &r.Session, &r.SKU, &r.Quantity, &r.Address, &r.Version, &r.Epoch, &r.Price, &r.Digest, &r.Snapshot, &r.Event, &r.Trace, &r.Created, &r.Updated, &r.Status, &r.Failure, &r.Order)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	return
}

// Lock parent before session, then request and user limit.
func (t Tx) Offer(sid, sku uint64, lock bool) (a api.Activity, v api.Session, x api.Item, e error) {
	// Published SKUs are immutable. Take the activity lock first for
	// admission, consistent with management's parent-before-session order.
	if lock {
		id, err := t.Parent(sid)
		if err != nil {
			e = err
			return
		}
		a, e = readActivity(t.QueryRowContext(t.Ctx, "SELECT "+activityColumns+" FROM seckill_activity WHERE id=? FOR SHARE", id))
		if e != nil {
			return
		}
	}
	q := `SELECT s.id,s.activity_id,s.start_at,s.end_at,s.status,s.version,s.epoch,s.admission_enabled,
 COALESCE(i.sku_id,0),COALESCE(i.seckill_price,0),COALESCE(i.planned_quota,0),COALESCE(i.per_user_limit,0)
 FROM seckill_session s LEFT JOIN seckill_session_sku i ON i.session_id=s.id AND i.sku_id=? WHERE s.id=?`
	if lock {
		q += " AND s.activity_id=? FOR SHARE"
	}
	args := []any{sku, sid}
	if lock {
		args = append(args, a.ID)
	}
	e = t.QueryRowContext(t.Ctx, q, args...).Scan(&v.ID, &v.ActivityID, &v.Start.Time, &v.End.Time, &v.Status, &v.Version, &v.Epoch, &v.Enabled, &x.SKU, &x.Price, &x.Quantity, &x.Limit)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	if e == nil && !lock {
		a, e = t.Activity(v.ActivityID, false)
	}
	return
}
func (t Tx) Prepare(r api.Request, address, sku []byte, until time.Time) error {
	return t.One(`INSERT INTO seckill_request(request_no,user_id,session_id,sku_id,quantity,request_key,request_digest,snapshot_digest,session_version,epoch,address_id,address_snapshot,sku_snapshot,unit_price,currency_code,trace_id,event_id,created_at,locked_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'CNY',?,?,?,?)`, r.No, r.User, r.Session, r.SKU, r.Quantity, r.Key, r.Digest, r.Snapshot, r.Version, r.Epoch, r.Address, address, sku, r.Price, r.Trace, r.Event, r.Created, until)
}
func (t Tx) Decide(r api.Request, reason string, at time.Time) error {
	if reason != "" {
		return t.One("UPDATE seckill_request SET status='REJECTED',failure_code=?,version=version+1,locked_until=NULL WHERE request_no=? AND status='PREPARED' AND version=1", reason, r.No)
	}
	return t.One("UPDATE seckill_request SET status='ACCEPTED',accepted_at=?,version=version+1,locked_until=NULL WHERE request_no=? AND status='PREPARED' AND version=1", at, r.No)
}

func (t Tx) Unpaused(sid uint64) error {
	var paused bool
	e := t.QueryRowContext(t.Ctx, "SELECT rebuild_until IS NOT NULL FROM seckill_session WHERE id=? FOR SHARE", sid).Scan(&paused)
	if e == nil && paused {
		return api.ErrState
	}
	return e
}
