package application

import (
	"context"
	"errors"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
	db "ordersys/internal/modules/inventory/infrastructure"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
)

var _ api.QuotaService = (*Service)(nil)

func validQuota(k api.QuotaKey) bool {
	return k.SessionID > 0 && k.SKU > 0 && k.Warehouse == api.DefaultWarehouse
}
func (s *Service) QueryQuota(ctx context.Context, k api.QuotaKey) (v api.Quota, err error) {
	if !validQuota(k) {
		return v, api.ErrInvalid
	}
	err = s.run(ctx, true, func(t db.Tx) error { var e error; v, e = t.Quota(k, false); return e })
	return
}

func (s *Service) AllocateQuota(ctx context.Context, k api.QuotaKey, n uint64) (api.QuotaReceipt, error) {
	return s.controlQuota(ctx, k, domain.Allocate, n)
}
func (s *Service) StopReturn(ctx context.Context, k api.QuotaKey, version uint64) (api.QuotaReceipt, error) {
	return s.controlQuota(ctx, k, domain.Stop, version)
}
func (s *Service) DrainQuota(ctx context.Context, k api.QuotaKey, version uint64) (api.QuotaReceipt, error) {
	return s.controlQuota(ctx, k, domain.Drain, version)
}

func (s *Service) controlQuota(ctx context.Context, k api.QuotaKey, op string, n uint64) (r api.QuotaReceipt, err error) {
	if !validQuota(k) || n == 0 {
		return r, api.ErrInvalid
	}
	key := strconv.FormatUint(n, 10)
	if op == domain.Allocate {
		key = strconv.FormatUint(k.SessionID, 10)
	}
	err = s.run(ctx, false, func(t db.Tx) error {
		if op == domain.Allocate {
			if e := t.Fence(k, false); e != nil {
				return e
			}
		}
		q, e := t.Quota(k, true)
		if e != nil && !(op == domain.Allocate && errors.Is(e, api.ErrMissing)) {
			return e
		}
		if op == domain.Allocate && q.Total != 0 && q.Total != n {
			return api.ErrConflict
		}
		if op != domain.Allocate && q.CloseVersion != 0 && q.CloseVersion != n {
			return api.ErrConflict
		}
		if op == domain.Allocate && q.Total != 0 || op == domain.Stop && q.CloseVersion != 0 || op == domain.Drain && q.Status == api.QuotaDrained {
			r, e = t.Receipt(k, op, key)
			return e
		}
		next, stock, e := domain.ChangeQuota(q, op, n)
		if e != nil {
			return e
		}
		r, e = t.SaveQuota(q, next, op, key, "", stock, n)
		return e
	})
	if err != nil {
		return api.QuotaReceipt{}, err
	}
	return
}
func (s *Service) QueryReservation(ctx context.Context, request string) (v api.QuotaReservation, err error) {
	if !domain.Number(request) {
		return v, api.ErrInvalid
	}
	err = s.run(ctx, true, func(t db.Tx) error { var e error; v, _, e = t.QuotaReservation(request, false); return e })
	return
}
func (s *Service) ReserveQuota(ctx context.Context, x api.QuotaRequest) (v api.QuotaReservation, err error) {
	if !validQuota(x.QuotaKey) || !domain.Number(x.RequestNo) || !domain.Number(x.OrderNo) || x.UserID == 0 || x.Quantity < 1 || x.Quantity > 999 {
		return v, api.ErrInvalid
	}
	hash, err := digest(x)
	if err != nil {
		return v, err
	}
	err = s.run(ctx, false, func(t db.Tx) error {
		q, e := t.ReservationQuota(x.QuotaKey)
		if e != nil && !errors.Is(e, api.ErrMissing) {
			return e
		}
		old, _, e := t.QuotaReservation(x.RequestNo, true)
		if e == nil {
			if old.QuotaRequest != x {
				return api.ErrConflict
			}
			v = old
			return nil
		}
		if !errors.Is(e, api.ErrMissing) {
			return e
		}
		if q.Total == 0 {
			return api.ErrMissing
		}
		id, e := db.UUID()
		if e != nil {
			return e
		}
		v = api.QuotaReservation{QuotaRequest: x, No: id, Status: api.Reserved}
		next, stock, e := domain.ChangeQuota(q, domain.Reserve, x.Quantity)
		if errors.Is(e, api.ErrInsufficient) {
			// Commit a negative decision so a late retry cannot take returned quota.
			v.Status = api.Rejected
			return t.InsertQuotaReservation(v, hash)
		}
		if e != nil {
			return e
		}
		if e = t.InsertQuotaReservation(v, hash); e != nil {
			return e
		}
		_, e = t.SaveQuota(q, next, domain.Reserve, x.RequestNo, id, stock, x.Quantity)
		return e
	})
	if err != nil {
		return api.QuotaReservation{}, err
	}
	if v.Status == api.Rejected {
		return v, api.ErrInsufficient
	}
	return
}
func (s *Service) ConfirmQuota(ctx context.Context, x api.QuotaDecision) (api.QuotaReceipt, error) {
	return s.finishQuota(ctx, x, domain.Confirm)
}
func (s *Service) ReleaseQuota(ctx context.Context, x api.QuotaDecision) (api.QuotaReceipt, error) {
	return s.finishQuota(ctx, x, domain.Release)
}
func (s *Service) finishQuota(ctx context.Context, x api.QuotaDecision, op string) (r api.QuotaReceipt, err error) {
	if !domain.Number(x.RequestNo) || !domain.Number(x.ReservationNo) || !domain.Number(x.OrderNo) {
		return r, api.ErrInvalid
	}
	err = s.run(ctx, false, func(t db.Tx) error {
		var e error
		r, e = s.finishQuotaTx(t, x, op)
		return e
	})
	if err != nil {
		return api.QuotaReceipt{}, err
	}
	return
}

func (s *Service) finishQuotaTx(t db.Tx, x api.QuotaDecision, op string) (api.QuotaReceipt, error) {
	var r api.QuotaReceipt
	// Locate without locking, then acquire stock -> quota -> reservation.
	first, _, e := t.QuotaReservation(x.RequestNo, false)
	if e != nil {
		return r, e
	}
	q, e := t.Quota(first.QuotaKey, true)
	if e != nil {
		return r, e
	}
	v, id, e := t.QuotaReservation(x.RequestNo, true)
	if e != nil {
		return r, e
	}
	if v.No != x.ReservationNo || v.OrderNo != x.OrderNo || v.QuotaKey != q.QuotaKey {
		return r, api.ErrConflict
	}
	status := api.Confirmed
	if op == domain.Release {
		status = api.Released
	}
	if v.Status == status {
		return t.Receipt(v.QuotaKey, op, v.RequestNo)
	}
	if v.Status != api.Reserved {
		return r, api.ErrTerminal
	}
	next, stock, e := domain.ChangeQuota(q, op, v.Quantity)
	if e != nil {
		return r, e
	}
	if e = t.Finish(id, status, time.Now().UTC().Truncate(time.Millisecond)); e != nil {
		return r, e
	}
	r, e = t.SaveQuota(q, next, op, v.RequestNo, v.No, stock, v.Quantity)
	if e != nil || op == domain.Confirm {
		return r, e
	}
	payload := api.Reservation{No: v.No, BizNo: v.OrderNo, Status: status, Items: []api.Line{{SKU: v.SKU, Warehouse: v.Warehouse, Quantity: v.Quantity}}}
	return r, s.emit(t, "InventoryReservationReleased", api.ReleaseRoutingKey, "InventoryReservation", contract.ID(v.No), "", payload)
}

// CancelAllocation applies only to an unpublished session. The fence commits
// before cleanup so replay can finish after any interruption.
func (s *Service) CancelAllocation(ctx context.Context, k api.QuotaKey, version uint64) error {
	if !validQuota(k) || version == 0 {
		return api.ErrInvalid
	}
	if err := s.run(ctx, false, func(t db.Tx) error { return t.Fence(k, true) }); err != nil {
		return err
	}
	q, err := s.QueryQuota(ctx, k)
	if errors.Is(err, api.ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if q.Reserved != 0 || q.Sold != 0 {
		return api.ErrConflict
	}
	if _, err = s.StopReturn(ctx, k, version); err != nil {
		return err
	}
	_, err = s.DrainQuota(ctx, k, version)
	return err
}
