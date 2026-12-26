package domain

import (
	"errors"
	"math"
	"ordersys/internal/modules/inventory/api"
	"testing"
)

func TestStockTransitions(t *testing.T) {
	initial := api.Stock{Total: 100, Available: 60, Reserved: 20, Locked: 5, Sold: 15}
	for _, tc := range []struct {
		op                               string
		delta                            int64
		total, available, reserved, sold uint64
		err                              error
	}{
		{Adjust, -10, 90, 50, 20, 15, nil}, {Adjust, -61, 100, 60, 20, 15, api.ErrInsufficient},
		{Reserve, 60, 100, 0, 80, 15, nil}, {Reserve, 61, 100, 60, 20, 15, api.ErrInsufficient},
		{Release, 10, 100, 70, 10, 15, nil}, {Confirm, 20, 100, 60, 0, 35, nil},
		{Release, 21, 100, 60, 20, 15, api.ErrTerminal}, {Adjust, math.MinInt64, 100, 60, 20, 15, api.ErrInsufficient},
		{Adjust, 0, 100, 60, 20, 15, api.ErrInvalid}, {Confirm, 1000, 100, 60, 20, 15, api.ErrInvalid},
	} {
		s, e := Move(initial, tc.op, tc.delta)
		if !errors.Is(e, tc.err) || !Balanced(s) || s.Total != tc.total || s.Available != tc.available || s.Reserved != tc.reserved || s.Sold != tc.sold || s.Locked != 5 {
			t.Fatalf("%+v: %+v %v", tc, s, e)
		}
	}
	if Balanced(api.Stock{Available: math.MaxUint64, Reserved: 1}) {
		t.Fatal("wraparound")
	}
	if _, e := Move(api.Stock{Total: math.MaxUint64, Available: 1, Sold: math.MaxUint64 - 1}, Adjust, 1); !errors.Is(e, api.ErrOverflow) {
		t.Fatal(e)
	}
}
