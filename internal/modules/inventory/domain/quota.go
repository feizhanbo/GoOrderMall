package domain

import (
	"math"
	"ordersys/internal/modules/inventory/api"
)

const (
	Allocate    = "ALLOCATE"
	Stop        = "STOP_RETURN"
	Drain       = "DRAIN"
	LockStock   = "QUOTA_LOCK"
	SellStock   = "QUOTA_SALE"
	UnlockStock = "QUOTA_RETURN"
)

func QuotaBalanced(q api.Quota) bool {
	n := q.Total
	for _, x := range []uint64{q.Available, q.Reserved, q.Sold, q.Released} {
		if x > n {
			return false
		}
		n -= x
	}
	return n == 0
}

// ChangeQuota returns the paired stock movement, if locked stock changes.
func ChangeQuota(q api.Quota, op string, n uint64) (api.Quota, string, error) {
	if !QuotaBalanced(q) || q.Version == math.MaxUint64 {
		return q, "", api.ErrOverflow
	}
	stock := ""
	switch op {
	case Allocate:
		if q.Total != 0 || n == 0 {
			return q, "", api.ErrConflict
		}
		q.Status = api.QuotaOpen
		q.Total = n
		q.Available = n
		stock = LockStock
	case Stop:
		if q.Status != api.QuotaOpen || n == 0 {
			return q, "", api.ErrConflict
		}
		q.CloseVersion = n
		q.Status = api.QuotaStopped
	case Drain:
		if q.Status != api.QuotaStopped || n != q.CloseVersion {
			return q, "", api.ErrConflict
		}
		q.Status = api.QuotaDrained
		q.Released += q.Available
		q.Available = 0
		stock = UnlockStock
	case Reserve:
		if n == 0 || n > 999 {
			return q, "", api.ErrInvalid
		}
		if q.Status == api.QuotaDrained || q.Available < n {
			return q, "", api.ErrInsufficient
		}
		q.Available -= n
		q.Reserved += n
	case Confirm, Release:
		if n == 0 || n > 999 || q.Reserved < n {
			return q, "", api.ErrTerminal
		}
		q.Reserved -= n
		if op == Confirm {
			q.Sold += n
			stock = SellStock
		} else if q.Status == api.QuotaOpen {
			q.Available += n
		} else {
			q.Released += n
			stock = UnlockStock
		}
	default:
		return q, "", api.ErrInvalid
	}
	q.Version++
	return q, stock, nil
}
