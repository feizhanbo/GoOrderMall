package domain

import (
	"math"
	"ordersys/internal/modules/seckill/api"
	"testing"
)

func TestApplyBounds(t *testing.T) {
	b := api.Balance{Limit: math.MaxUint32, Purchased: math.MaxUint32 - 1}
	if _, e := Apply(b, 2, api.Held); e != api.ErrExceeded {
		t.Fatal(e)
	}
	v, e := Apply(b, 1, api.Held)
	if e != nil || v.Reserved != 1 {
		t.Fatal(v, e)
	}
	v, e = Apply(v, 1, api.Purchased)
	if e != nil || v.Purchased != math.MaxUint32 || v.Reserved != 0 {
		t.Fatal(v, e)
	}
	if _, e = Apply(v, 1, api.Released); e == nil {
		t.Fatal("underflow")
	}
}
