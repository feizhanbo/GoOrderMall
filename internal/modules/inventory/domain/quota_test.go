package domain

import (
	"math"
	"ordersys/internal/modules/inventory/api"
	"testing"
)

func TestQuotaTransitions(t *testing.T) {
	q := api.Quota{}
	for _, step := range []struct {
		op      string
		n       uint64
		stock   string
		balance [4]uint64
	}{
		{Allocate, 10, LockStock, [4]uint64{10, 0, 0, 0}},
		{Reserve, 6, "", [4]uint64{4, 6, 0, 0}},
		{Release, 1, "", [4]uint64{5, 5, 0, 0}},
		{Stop, 3, "", [4]uint64{5, 5, 0, 0}},
		{Release, 2, UnlockStock, [4]uint64{5, 3, 0, 2}},
		{Drain, 3, UnlockStock, [4]uint64{0, 3, 0, 7}},
		{Confirm, 3, SellStock, [4]uint64{0, 0, 3, 7}},
	} {
		next, stock, e := ChangeQuota(q, step.op, step.n)
		if e != nil || stock != step.stock || !QuotaBalanced(next) || next.Version != q.Version+1 || [4]uint64{next.Available, next.Reserved, next.Sold, next.Released} != step.balance {
			t.Fatal(step, next, stock, e)
		}
		q = next
	}
	if _, _, e := ChangeQuota(q, Reserve, 1); e != api.ErrInsufficient {
		t.Fatal(e)
	}
	if QuotaBalanced(api.Quota{Available: math.MaxUint64, Sold: 1}) {
		t.Fatal("overflow")
	}
}
