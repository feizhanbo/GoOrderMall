package domain

import (
	"ordersys/internal/modules/cart/api"
	"testing"
)

func TestMergeAndLimits(t *testing.T) {
	for _, n := range []int{-1, 0, 1000, int(^uint(0) >> 1)} {
		if _, e := Add(nil, 1, n); e != api.ErrInvalid {
			t.Fatal(n, e)
		}
	}
	v, e := Add(nil, 7, 1)
	if e != nil || !v.Selected || v.Quantity != 1 {
		t.Fatal(v, e)
	}
	items := make([]api.Item, 200)
	items[0] = api.Item{ID: 1, SKUID: 7, Quantity: 998}
	v, e = Add(items, 7, 1)
	if e != nil || v.Selected || v.Quantity != 999 || v.ID != 1 {
		t.Fatal(v, e)
	}
	if _, e = Add(items, 7, 2); e != ErrLimit {
		t.Fatal(e)
	}
	if _, e = Add(items, 8, 1); e != ErrLimit {
		t.Fatal(e)
	}
}
func TestSelection(t *testing.T) {
	for _, ids := range [][]uint64{nil, {}, {1, 1}, {0}, make([]uint64, 201)} {
		if ValidateIDs(ids) != api.ErrInvalid {
			t.Fatal(ids)
		}
	}
	input := []api.Item{{ID: 1, Selected: true}, {ID: 2}, {ID: 3, Selected: true}}
	out, e := Select(input, []uint64{2, 1})
	if e != nil || len(out) != 2 || out[0] != input[1] || out[1] != input[0] {
		t.Fatal(out, e)
	}
	if out, e = Select(input, []uint64{1, 4}); out != nil || e != api.ErrMissing {
		t.Fatal(out, e)
	}
}
