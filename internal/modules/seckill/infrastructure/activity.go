package infrastructure

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/modules/seckill/domain"
	"ordersys/internal/shared/contract"
	"time"
)

func (t Tx) One(query string, args ...any) error {
	n, e := t.exec(query, args...)
	if e != nil {
		return e
	}
	if n != 1 {
		return api.ErrState
	}
	return nil
}
func (t Tx) Receipt(a api.Actor, op string, id uint64, digest []byte) (json.RawMessage, error) {
	var hash, data []byte
	e := t.QueryRowContext(t.Ctx, "SELECT request_digest,response FROM seckill_admin_write WHERE admin_id=? AND action_code=? AND resource_id=? AND request_key=?", a.ID, op, id, a.Key).Scan(&hash, &data)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(hash, digest) {
		return nil, api.ErrIdempotency
	}
	if len(data) == 0 {
		return nil, api.ErrState
	}
	return data, nil
}
func (t Tx) BeginWrite(a api.Actor, op string, id uint64, digest []byte) (json.RawMessage, error) {
	e := t.One("INSERT INTO seckill_admin_write(admin_id,action_code,resource_id,request_key,request_digest) VALUES(?,?,?,?,?)", a.ID, op, id, a.Key, digest)
	if errors.Is(e, api.ErrConflict) {
		return t.Receipt(a, op, id, digest)
	}
	return nil, e
}
func (t Tx) SaveResponse(a api.Actor, op string, id uint64, data json.RawMessage) error {
	return t.One("UPDATE seckill_admin_write SET response=? WHERE admin_id=? AND action_code=? AND resource_id=? AND request_key=? AND response IS NULL", []byte(data), a.ID, op, id, a.Key)
}
func (t Tx) Now() (time.Time, error) {
	var at time.Time
	e := t.QueryRowContext(t.Ctx, "SELECT UTC_TIMESTAMP(3)").Scan(&at)
	return at, e
}

const activityColumns = "id,activity_no,activity_name,start_at,end_at,status,version,COALESCE(publish_task_no,''),published_at IS NOT NULL"

func readActivity(row interface{ Scan(...any) error }) (v api.Activity, e error) {
	e = row.Scan(&v.ID, &v.No, &v.Name, &v.Start.Time, &v.End.Time, &v.Status, &v.Version, &v.Task, &v.Published)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	return
}
func (t Tx) Activity(id uint64, lock bool) (api.Activity, error) {
	q := "SELECT " + activityColumns + " FROM seckill_activity WHERE id=?"
	if lock {
		q += " FOR UPDATE"
	}
	return readActivity(t.QueryRowContext(t.Ctx, q, id))
}
func (t Tx) Sessions(id uint64) ([]api.Session, error) {
	rows, e := t.QueryContext(t.Ctx, `SELECT s.id,s.start_at,s.end_at,s.status,s.version,s.epoch,s.admission_enabled,i.sku_id,i.seckill_price,i.planned_quota,i.per_user_limit
 FROM seckill_session s JOIN seckill_session_sku i ON i.session_id=s.id WHERE s.activity_id=? ORDER BY s.id,i.sku_id`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var list []api.Session
	for rows.Next() {
		v := api.Session{ActivityID: id}
		var x api.Item
		if e = rows.Scan(&v.ID, &v.Start.Time, &v.End.Time, &v.Status, &v.Version, &v.Epoch, &v.Enabled, &x.SKU, &x.Price, &x.Quantity, &x.Limit); e != nil {
			return nil, e
		}
		if len(list) == 0 || list[len(list)-1].ID != v.ID {
			list = append(list, v)
		}
		last := &list[len(list)-1]
		last.Items = append(last.Items, x)
	}
	return list, rows.Err()
}
func (t Tx) List(page, size, offset uint64) (p contract.Page[api.Activity], e error) {
	p.Page = page
	p.PageSize = size
	p.Items = []api.Activity{}
	const where = " FROM seckill_activity WHERE published_at IS NOT NULL AND status<>'DISABLED'"
	if e = t.QueryRowContext(t.Ctx, "SELECT COUNT(*)"+where).Scan(&p.Total); e != nil {
		return
	}
	at, e := t.Now()
	if e != nil {
		return p, e
	}
	rows, e := t.QueryContext(t.Ctx, "SELECT "+activityColumns+where+" ORDER BY start_at DESC,id DESC LIMIT ? OFFSET ?", size, offset)
	if e != nil {
		return p, e
	}
	defer rows.Close()
	for rows.Next() {
		v, err := readActivity(rows)
		if err != nil {
			return p, err
		}
		v.Status = domain.State(v.Window, at)
		p.Items = append(p.Items, v)
	}
	return p, rows.Err()
}
func (t Tx) Parent(session uint64) (uint64, error) {
	var id uint64
	e := t.QueryRowContext(t.Ctx, "SELECT activity_id FROM seckill_session WHERE id=?", session).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		e = api.ErrMissing
	}
	return id, e
}
func (t Tx) InsertActivity(c api.Command) (api.Activity, error) {
	var a api.Activity
	e := t.One("INSERT INTO seckill_activity(activity_no,activity_name,start_at,end_at) VALUES(?,?,?,?)", c.ActivityNo, c.Name, c.Start.Time, c.End.Time)
	if e != nil {
		return a, e
	}
	if e = t.QueryRowContext(t.Ctx, "SELECT LAST_INSERT_ID()").Scan(&a.ID); e != nil {
		return a, e
	}
	return t.Activity(a.ID, false)
}
func (t Tx) InsertSession(c api.Command) (api.Session, error) {
	v := api.Session{Window: c.Window, ActivityID: c.ActivityID, Items: c.Items, Version: 1, Epoch: 1, Status: "DRAFT"}
	e := t.One("INSERT INTO seckill_session(session_no,activity_id,start_at,end_at) VALUES(?,?,?,?)", c.SessionNo, c.ActivityID, c.Start.Time, c.End.Time)
	if e != nil {
		return v, e
	}
	if e = t.QueryRowContext(t.Ctx, "SELECT LAST_INSERT_ID()").Scan(&v.ID); e != nil {
		return v, e
	}
	for _, x := range c.Items {
		if e = t.One("INSERT INTO seckill_session_sku(session_id,sku_id,seckill_price,planned_quota,per_user_limit) VALUES(?,?,?,?,?)", v.ID, x.SKU, x.Price, x.Quantity, x.Limit); e != nil {
			return v, e
		}
	}
	return v, t.One("UPDATE seckill_activity SET version=version+1 WHERE id=? AND version=?", c.ActivityID, c.Version)
}
func (t Tx) Edit(c api.Command) error {
	return t.One("UPDATE seckill_activity SET activity_name=?,start_at=?,end_at=?,version=version+1 WHERE id=? AND version=?", c.Name, c.Start.Time, c.End.Time, c.ActivityID, c.Version)
}
func (t Tx) Freeze(a api.Activity, task string) error {
	return t.One("UPDATE seckill_activity SET publish_task_no=?,version=version+1 WHERE id=? AND version=? AND publish_task_no IS NULL", task, a.ID, a.Version)
}
func (t Tx) Disable(a api.Activity, count int) error {
	if e := t.One("UPDATE seckill_activity SET status='DISABLED',version=version+1 WHERE id=? AND version=?", a.ID, a.Version); e != nil {
		return e
	}
	n, e := t.exec("UPDATE seckill_session SET status=IF(end_at<=UTC_TIMESTAMP(3) AND admission_enabled=1,'CLOSED','DISABLED'),admission_enabled=0,epoch=IF(close_epoch IS NULL,epoch+1,epoch),close_epoch=COALESCE(close_epoch,epoch) WHERE activity_id=?", a.ID)
	if e == nil && int(n) != count {
		return api.ErrState
	}
	return e
}
func (t Tx) Publish(a api.Activity, sessions []api.Session, at time.Time) error {
	for _, v := range sessions {
		if !at.Before(v.End.Time) {
			return api.ErrState
		}
		if e := t.One("UPDATE seckill_session SET status=?,warmed_at=?,admission_enabled=1 WHERE id=? AND version=? AND epoch=? AND admission_enabled=0 AND end_at>UTC_TIMESTAMP(3)", domain.State(v.Window, at), at, v.ID, v.Version, v.Epoch); e != nil {
			return e
		}
	}
	return t.One("UPDATE seckill_activity SET status=?,published_at=? WHERE id=? AND version=? AND published_at IS NULL AND status='DRAFT' AND end_at>UTC_TIMESTAMP(3)", domain.State(a.Window, at), at, a.ID, a.Version)
}
