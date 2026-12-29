package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	risk "ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/modules/seckill/domain"
	db "ordersys/internal/modules/seckill/infrastructure"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"time"
)

const VerifyTask = "seckill.verify.v1"

type Admission struct {
	Campaigns
	Users user.Addresses
	Risks risk.Service
}

func (s Admission) lookup(ctx context.Context, r api.Request) (out api.Request, e error) {
	return s.Store.Lookup(ctx, r.No, r.User, r.Session, r.Key)
}
func result(r api.Request) (api.Result, error) {
	if r.Status == "REJECTED" {
		return api.Result{}, api.Denial(r.Failure)
	}
	out := api.Result{No: r.No, Status: r.Status, Updated: contract.Timestamp{Time: r.Updated}}
	switch r.Status {
	case "ACCEPTED", "PROCESSING":
	case "ORDER_CREATED":
		if r.Order == "" {
			return api.Result{}, api.ErrState
		}
		out.Order = &r.Order
	case "FAILED", "COMPENSATED":
		msg := "秒杀订单创建失败"
		out.Code = &r.Failure
		out.Message = &msg
	default:
		return api.Result{}, api.Denial("SYSTEM_BUSY")
	}
	return out, nil
}
func (s Admission) Query(ctx context.Context, uid uint64, no string) (api.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if uid == 0 || !domain.Number(no) {
		return api.Result{}, api.ErrInvalid
	}
	r, e := s.lookup(ctx, api.Request{No: no, User: uid})
	if e != nil {
		return api.Result{}, e
	}
	if r.Status == "REJECTED" {
		return api.Result{}, api.ErrMissing
	}
	return result(r)
}
func replay(r api.Request, d []byte) (any, int, error) {
	if !bytes.Equal(r.Digest, d) {
		return nil, 0, api.ErrIdempotency
	}
	v, e := result(r)
	return v, 200, e
}

func (s Admission) Submit(ctx context.Context, in risk.Input, c api.Submit) (any, int, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if in.UserID == 0 || in.SessionID == 0 || in.TraceID == "" || c.Address == 0 || c.Version == 0 || c.SKU == 0 || c.Quantity == 0 || c.Quantity > 999 {
		return nil, 0, api.ErrInvalid
	}
	raw, e := json.Marshal([]any{number(in.SessionID), number(c.SKU), c.Quantity, number(c.Address), number(c.Version)})
	if e != nil {
		return nil, 0, e
	}
	digest := sha256.Sum256(raw)
	r := api.Request{Submit: c, Session: in.SessionID, User: in.UserID, Key: in.RequestKey, Trace: in.TraceID, Digest: digest[:]}
	old, e := s.lookup(ctx, r)
	if e == nil {
		return replay(old, r.Digest)
	}
	if !errors.Is(e, api.ErrMissing) {
		return nil, 0, e
	}
	in.Scene = "SECKILL"
	in.Realm = "USER"
	decision, e := s.Risks.Check(ctx, in)
	if e != nil {
		return nil, 0, e
	}
	if !decision.Allowed() {
		return nil, 0, api.Denial(decision.Code)
	}
	var a api.Activity
	var v api.Session
	var x api.Item
	e = s.Store.Within(ctx, true, func(t db.Tx) error {
		var err error
		a, v, x, err = t.Offer(r.Session, c.SKU, false)
		if err != nil {
			return err
		}
		r.Price = x.Price
		r.Epoch = v.Epoch
		now, err := t.Now()
		if err != nil {
			return err
		}
		if code := domain.Admission(a, v, x, r, now); code != "" {
			return api.Denial(code)
		}
		return nil
	})
	if e != nil {
		return nil, 0, e
	}
	if e = s.Cache.Ready(ctx, v); e != nil {
		return nil, 0, e
	}
	addr, e := s.Users.GetAddressSnapshot(ctx, r.User, c.Address)
	if e != nil {
		return nil, 0, e
	}
	views, e := s.Products.GetSKUViews(ctx, []uint64{c.SKU}, true)
	if e != nil {
		return nil, 0, e
	}
	item, ok := views[c.SKU]
	if !ok || item.Currency != "CNY" {
		return nil, 0, api.ErrSKU
	}
	if !item.Available {
		return nil, 0, api.Denial("PRODUCT_OFF_SHELF")
	}
	if item.Attributes == nil {
		item.Attributes = map[string]string{}
	}
	address, e := json.Marshal(addr)
	if e != nil {
		return nil, 0, e
	}
	var fields map[string]any
	if e = json.Unmarshal(address, &fields); e != nil {
		return nil, 0, e
	}
	sku := map[string]any{"sku_id": number(c.SKU), "product_id": number(item.ProductID), "sku_name": item.SKUName, "product_name": item.ProductName, "attributes": item.Attributes}
	product, e := json.Marshal(sku)
	if e != nil {
		return nil, 0, e
	}
	raw, e = json.Marshal([]any{number(r.User), number(r.Session), number(c.Version), number(c.SKU), c.Quantity, fields, sku, r.Price, "CNY"})
	if e != nil {
		return nil, 0, e
	}
	snap := sha256.Sum256(raw)
	r.Snapshot = snap[:]
	id, e := identifier()
	if e != nil {
		return nil, 0, e
	}
	r.No = "SKR" + id
	r.Event, e = identifier()
	if e != nil {
		return nil, 0, e
	}
	e = s.prepare(ctx, &r, address, product)
	if errors.Is(e, api.ErrConflict) {
		r.No = ""
		old, e = s.lookup(ctx, r)
		if e == nil {
			return replay(old, r.Digest)
		}
	}
	if e != nil {
		return nil, 0, e
	}
	reason, e := s.Cache.Queue(ctx, r, a, x, "admit")
	if e != nil {
		return nil, 0, e
	}
	reason, e = s.finish(ctx, r, reason)
	if e != nil {
		return nil, 0, e
	}
	if reason != "" {
		return nil, 0, api.Denial(reason)
	}
	return api.Accepted{No: r.No, Status: "ACCEPTED", Message: "抢购请求已受理，请查询处理结果"}, 202, nil
}

// The task is committed with PREPARED even if the HTTP process dies before EVAL.
func (s Admission) prepare(ctx context.Context, r *api.Request, address, sku []byte) error {
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		now, e := t.Now()
		if e != nil {
			return e
		}
		var ready bool
		if e = t.QueryRowContext(ctx, "SELECT admission_enabled=1 AND epoch=? AND rebuild_until IS NULL FROM seckill_session WHERE id=? FOR SHARE", r.Epoch, r.Session).Scan(&ready); e != nil {
			return e
		}
		if !ready {
			return api.ErrState
		}
		r.Created = now
		until := now.Add(30 * time.Second)
		if e = t.Prepare(*r, address, sku, until); e != nil {
			return e
		}
		w, e := tasks.Bind(t.Tx, s.Timeout)
		if e != nil {
			return e
		}
		no, e := identifier()
		if e != nil {
			return e
		}
		payload, e := json.Marshal(map[string]string{"request_no": r.No})
		if e != nil {
			return e
		}
		_, _, e = w.Enqueue(ctx, tasks.Request{No: no, Key: VerifyTask + ":" + r.No, Type: VerifyTask, BizKey: r.No, Payload: payload, TraceID: r.Trace, NextRunAt: until, MaxAttempts: 10})
		return e
	})
}
func (s Admission) finish(ctx context.Context, r api.Request, reason string) (string, error) {
	e := s.Store.Within(ctx, false, func(t db.Tx) error {
		a, v, x, err := t.Offer(r.Session, r.SKU, true)
		if err != nil {
			return err
		}
		if err = t.Unpaused(r.Session); err != nil {
			return err
		}
		current, err := t.Request(r.No, r.User, 0, "", true)
		if err != nil {
			return err
		}
		if current.Status != "PREPARED" {
			reason = current.Failure
			return nil
		}
		at, err := t.Now()
		if err != nil {
			return err
		}
		if reason == "" {
			reason = domain.Admission(a, v, x, r, at)
		}
		if reason == "" {
			balance, err := t.Balance(api.LimitKey{SessionID: r.Session, SKU: r.SKU, UserID: r.User}, true)
			if err != nil && !errors.Is(err, api.ErrMissing) {
				return err
			}
			if uint64(balance.Reserved)+uint64(balance.Purchased)+uint64(r.Quantity) > uint64(x.Limit) {
				reason = "SECKILL_LIMIT_EXCEEDED"
			}
		}
		if reason == "" {
			_, err = t.Hold(api.Hold{LimitKey: api.LimitKey{SessionID: r.Session, SKU: r.SKU, UserID: r.User}, RequestNo: r.No, Quantity: r.Quantity, Limit: x.Limit})
			if err != nil {
				return err
			}
		}
		return t.Decide(r, reason, at)
	})
	if e == nil && reason != "" {
		_, e = s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "undo")
	}
	return reason, e
}

func (s Admission) Registration() tasks.Registration {
	return tasks.Registration{Type: VerifyTask, Concurrency: 1, Handler: func(ctx context.Context, task tasks.Task) error {
		ctx, cancel := context.WithTimeout(ctx, s.Timeout)
		defer cancel()
		var data struct {
			No string `json:"request_no"`
		}
		if json.Unmarshal(task.Payload, &data) != nil || data.No == "" || data.No != task.BizKey {
			return tasks.Permanent(api.ErrInvalid)
		}
		r, e := s.lookup(ctx, api.Request{No: data.No})
		if e != nil {
			return tasks.Retryable(e)
		}
		switch r.Status {
		case "PREPARED":
			reason, err := s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "probe")
			if err != nil {
				return tasks.Retryable(err)
			}
			_, e = s.finish(ctx, r, reason)
		case "FAILED":
			e = s.undoFailed(ctx, r)
		case "REJECTED":
			if r.Failure == "SECKILL_VERSION_CONFLICT" {
				return nil
			}
			_, e = s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "undo")
		}
		return tasks.Retryable(e)
	}}
}
