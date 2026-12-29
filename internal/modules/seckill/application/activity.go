package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	audit "ordersys/internal/modules/audit/api"
	inv "ordersys/internal/modules/inventory/api"
	product "ordersys/internal/modules/product/api"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/modules/seckill/domain"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
	"time"
)

const WarmTask = "seckill.warm.v1"
const CancelTask = "seckill.cancel.v1"

type Campaigns struct {
	Store     db.Store
	Products  product.Service
	Inventory inv.QuotaService
	Cache     db.Cache
	Timeout   time.Duration
}

func identifier() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func number(n uint64) string { return strconv.FormatUint(n, 10) }
func (s Campaigns) products(ctx context.Context, items []api.Item) error {
	ids := make([]uint64, len(items))
	for i, x := range items {
		ids[i] = x.SKU
	}
	views, e := s.Products.GetSKUViews(ctx, ids, false)
	if e != nil {
		return e
	}
	for _, id := range ids {
		if v := views[id]; !v.Available || v.Currency != "CNY" {
			return api.ErrSKU
		}
	}
	return nil
}
func (s Campaigns) Manage(ctx context.Context, a api.Actor, op string, c api.Command) (json.RawMessage, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if a.ID == 0 || len(a.Key) != 36 {
		return nil, false, api.ErrInvalid
	}
	if e := domain.ValidateCommand(op, c); e != nil {
		return nil, false, e
	}
	raw, e := json.Marshal([]any{c.ActivityID, c.Version, c.ActivityNo, c.SessionNo, c.Name, c.Start.Time, c.End.Time, c.Items, c.Reason})
	if e != nil {
		return nil, false, e
	}
	hash := sha256.Sum256(raw)
	var data json.RawMessage
	if op == api.AddSession {
		// Replay is independent of subsequent product changes.
		e = s.Store.Within(ctx, true, func(t db.Tx) error { var err error; data, err = t.Receipt(a, op, c.ActivityID, hash[:]); return err })
		if e != nil || data != nil {
			return data, false, e
		}
		if e = s.products(ctx, c.Items); e != nil {
			return nil, false, e
		}
	}
	fresh := false
	e = s.Store.Within(ctx, false, func(t db.Tx) error {
		var err error
		data, err = t.BeginWrite(a, op, c.ActivityID, hash[:])
		if err != nil || data != nil {
			return err
		}
		fresh = true
		result, id, version, err := s.change(t, a, op, c)
		if err != nil {
			return err
		}
		if err = s.audit(t, a, op, id, version, c.Reason); err != nil {
			return err
		}
		data, err = json.Marshal(result)
		if err != nil {
			return err
		}
		return t.SaveResponse(a, op, c.ActivityID, data)
	})
	if e != nil {
		return nil, false, e
	}
	return data, fresh, nil
}
func (s Campaigns) change(t db.Tx, actor api.Actor, op string, c api.Command) (any, uint64, uint64, error) {
	if op == api.Create {
		a, e := t.InsertActivity(c)
		return a, a.ID, a.Version, e
	}
	a, e := t.Activity(c.ActivityID, true)
	if e != nil {
		return nil, 0, 0, e
	}
	if a.Version != c.Version {
		return nil, 0, 0, api.ErrVersion
	}
	at, e := t.Now()
	if e != nil {
		return nil, 0, 0, e
	}
	if a.Status == "DISABLED" || a.Published && !at.Before(a.End.Time) || op != api.Disable && (a.Status != "DRAFT" || a.Task != "") {
		return nil, 0, 0, api.ErrState
	}
	if op == api.AddSession {
		if !domain.Contains(a.Window, c.Window) {
			return nil, 0, 0, api.ErrInvalid
		}
		v, err := t.InsertSession(c)
		return v, v.ID, v.Version, err
	}
	sessions, e := t.Sessions(a.ID)
	if e != nil {
		return nil, 0, 0, e
	}
	switch op {
	case api.Edit:
		for _, v := range sessions {
			if !domain.Contains(c.Window, v.Window) {
				return nil, 0, 0, api.ErrInvalid
			}
		}
		e = t.Edit(c)
	case api.Publish:
		if len(sessions) == 0 || !at.Before(a.End.Time) {
			return nil, 0, 0, api.ErrState
		}
		for _, v := range sessions {
			if !at.Before(v.End.Time) {
				return nil, 0, 0, api.ErrState
			}
		}
		no, err := s.enqueue(t, actor, a, WarmTask)
		if err != nil {
			return nil, 0, 0, err
		}
		return api.Receipt{ActivityID: a.ID, Task: no, Accepted: true}, a.ID, a.Version + 1, t.Freeze(a, no)
	case api.Disable:
		e = t.Disable(a, len(sessions))
		if e == nil && !a.Published && a.Task != "" {
			_, e = s.enqueue(t, actor, a, CancelTask)
		}
	default:
		return nil, 0, 0, api.ErrInvalid
	}
	if e != nil {
		return nil, 0, 0, e
	}
	a, e = t.Activity(a.ID, false)
	return a, a.ID, a.Version, e
}
func (s Campaigns) enqueue(t db.Tx, actor api.Actor, a api.Activity, kind string) (string, error) {
	no, e := identifier()
	if e != nil {
		return "", e
	}
	payload, e := json.Marshal(api.Job{ID: a.ID, Version: a.Version + 1})
	if e != nil {
		return "", e
	}
	w, e := tasks.Bind(t.Tx, s.Timeout)
	if e != nil {
		return "", e
	}
	_, _, e = w.Enqueue(t.Ctx, tasks.Request{No: no, Key: fmt.Sprintf("%s:%d:%d", kind, a.ID, a.Version+1), Type: kind, BizKey: number(a.ID), Payload: payload, TraceID: actor.Trace, NextRunAt: time.Now().UTC(), MaxAttempts: 10})
	return no, e
}
func (s Campaigns) audit(t db.Tx, a api.Actor, op string, id, version uint64, reason string) error {
	uid := contract.ID(number(a.ID))
	target := contract.ID(number(id))
	kind := "SeckillActivity"
	if op == api.AddSession {
		kind = "SeckillSession"
	}
	snap, e := json.Marshal(map[string]string{"version": number(version)})
	if e != nil {
		return e
	}
	p := audit.Payload{OperatorType: "ADMIN", OperatorID: &uid, Module: "seckill", Action: op, TargetType: kind, TargetID: target, RequestID: a.Request, Reason: reason, After: snap}
	body, e := json.Marshal(p)
	if e != nil {
		return e
	}
	no, e := identifier()
	if e != nil {
		return e
	}
	env := event.Envelope{EventID: no, EventType: "AdminOperationRecorded", EventVersion: 1, OccurredAt: contract.Timestamp{Time: time.Now().UTC().Truncate(time.Millisecond)}, Producer: "seckill", AggregateType: kind, AggregateID: target, TraceID: a.Trace, Payload: body}
	if _, e = audit.Decode(env); e != nil {
		return e
	}
	w, e := outbox.Bind(t.Tx, s.Timeout)
	if e != nil {
		return e
	}
	return w.Append(t.Ctx, outbox.Record{Envelope: env, RoutingKey: "audit.operation.recorded.v1"})
}
func (s Campaigns) List(ctx context.Context, page, size, off uint64) (p contract.Page[api.Activity], err error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	err = s.Store.Within(ctx, true, func(t db.Tx) error { var e error; p, e = t.List(page, size, off); return e })
	return
}
func (s Campaigns) Detail(ctx context.Context, id uint64, session bool) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var result any
	err := s.Store.Within(ctx, true, func(t db.Tx) error {
		parent := id
		var e error
		if session {
			parent, e = t.Parent(id)
			if e != nil {
				return e
			}
		}
		a, e := t.Activity(parent, false)
		if e != nil {
			return e
		}
		if !a.Published || a.Status == "DISABLED" {
			return api.ErrMissing
		}
		list, e := t.Sessions(parent)
		if e != nil {
			return e
		}
		at, e := t.Now()
		if e != nil {
			return e
		}
		a.Status = domain.State(a.Window, at)
		for i := range list {
			v := &list[i]
			if !v.Enabled && at.Before(v.End.Time) {
				return api.ErrMissing
			}
			v.Status = domain.State(v.Window, at)
			if session && v.ID == id {
				result = *v
				return nil
			}
		}
		if session {
			return api.ErrMissing
		}
		result = api.Detail{Activity: a, Sessions: list}
		return nil
	})
	return result, err
}
