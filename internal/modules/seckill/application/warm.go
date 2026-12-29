package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/tasks"
	"reflect"
)

func (s Campaigns) Registrations() []tasks.Registration {
	return []tasks.Registration{{Type: WarmTask, Handler: s.handle, Concurrency: 1}, {Type: CancelTask, Handler: s.handle, Concurrency: 1}}
}
func (s Campaigns) handle(ctx context.Context, task tasks.Task) error {
	var job api.Job
	decoder := json.NewDecoder(bytes.NewReader(task.Payload))
	decoder.DisallowUnknownFields()
	if task.Type != WarmTask && task.Type != CancelTask || !json.Valid(task.Payload) || decoder.Decode(&job) != nil || job.ID == 0 || job.Version == 0 || task.BizKey != number(job.ID) {
		return tasks.Permanent(api.ErrInvalid)
	}
	e := s.execute(ctx, task, job)
	if errors.Is(e, api.ErrState) || errors.Is(e, api.ErrMissing) {
		return tasks.Permanent(e)
	}
	return tasks.Retryable(e)
}

func (s Campaigns) execute(ctx context.Context, task tasks.Task, job api.Job) error {
	var a api.Activity
	var list []api.Session
	cancel := task.Type == CancelTask
	e := s.Store.Within(ctx, true, func(t db.Tx) error {
		var err error
		a, err = t.Activity(job.ID, false)
		if err != nil {
			return err
		}
		if !cancel && (a.Status == "DISABLED" || a.Published) {
			return nil
		}
		if job.Version != a.Version || a.Task == "" || cancel && (a.Published || a.Status != "DISABLED") || !cancel && a.Task != task.No {
			return api.ErrState
		}
		list, err = t.Sessions(a.ID)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return api.ErrState
		}
		if cancel {
			return nil
		}
		now, err := t.Now()
		if err != nil {
			return err
		}
		for _, v := range list {
			if !now.Before(v.End.Time) {
				return api.ErrState
			}
			var used bool
			if err = t.QueryRowContext(t.Ctx, "SELECT EXISTS(SELECT 1 FROM seckill_user_quota WHERE session_id=? AND (reserved_qty>0 OR purchased_qty>0))", v.ID).Scan(&used); err != nil {
				return err
			}
			if used {
				return api.ErrState
			}
		}
		return nil
	})
	if e != nil || list == nil {
		return e
	}
	if cancel {
		for _, v := range list {
			for _, x := range v.Items {
				if e = s.Inventory.CancelAllocation(ctx, quotaKey(v, x), a.Version); e != nil {
					return e
				}
			}
		}
		for _, v := range list {
			if e = s.Cache.Cancel(ctx, v); e != nil {
				return e
			}
		}
		return nil
	}
	for _, v := range list {
		if e = s.products(ctx, v.Items); e != nil {
			return e
		}
	}
	for _, verify := range []bool{false, true} {
		for _, v := range list {
			var quotas []inv.Quota
			for _, x := range v.Items {
				k := quotaKey(v, x)
				if !verify {
					if _, e = s.Inventory.AllocateQuota(ctx, k, x.Quantity); e != nil {
						return e
					}
				}
				q, err := s.Inventory.QueryQuota(ctx, k)
				if err != nil {
					return err
				}
				if q.Status != inv.QuotaOpen || q.Total != x.Quantity || q.Available != q.Total || q.Version != 1 {
					return api.ErrVersion
				}
				quotas = append(quotas, q)
			}
			if e = s.Cache.Stage(ctx, a, v, quotas, verify); e != nil {
				return e
			}
		}
	}
	// Publish only after external I/O, under the same parent lock as disable.
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		current, err := t.Activity(a.ID, true)
		if err != nil {
			return err
		}
		if current.Status == "DISABLED" || current.Published {
			return nil
		}
		if current != a {
			return api.ErrVersion
		}
		sessions, err := t.Sessions(a.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(list, sessions) {
			return api.ErrVersion
		}
		at, err := t.Now()
		if err != nil {
			return err
		}
		return t.Publish(a, list, at)
	})
}
func quotaKey(v api.Session, x api.Item) inv.QuotaKey {
	return inv.QuotaKey{SessionID: v.ID, SKU: x.SKU, Warehouse: inv.DefaultWarehouse}
}
