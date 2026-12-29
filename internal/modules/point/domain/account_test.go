package domain

import (
	"math"
	"ordersys/internal/modules/point/api"
	"testing"
)

func TestGrantBounds(t *testing.T) {
	a, e := Move(api.Account{}, "GRANT", math.MaxInt64)
	if e != nil || a.Available != math.MaxInt64 || a.Earned != a.Available {
		t.Fatal(a, e)
	}
	for _, n := range []int64{-1, 0, 1} {
		if got, e := Move(a, "GRANT", n); e == nil || got != a {
			t.Fatal(got, e)
		}
	}
}
