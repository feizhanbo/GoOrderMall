package domain

import (
	"ordersys/internal/modules/point/api"
	"testing"
)

func TestFrozenBalance(t *testing.T) {
	a := api.Account{Available: 100, Earned: 100}
	b, e := Move(a, "FREEZE", 40)
	if e != nil || b.Frozen != 40 || b.Available != 60 || b.Spent != 0 {
		t.Fatal(b, e)
	}
	if c, e := Move(b, "FREEZE", 61); c != b || e != api.ErrInsufficient {
		t.Fatal(c, e)
	}
	if c, e := Move(b, "RELEASE", 40); c != a || e != nil {
		t.Fatal(c, e)
	}
	c, e := Move(b, "CONSUME", 40)
	if e != nil || c.Frozen != 0 || c.Spent != 40 || c.Available != 60 {
		t.Fatal(c, e)
	}
	if _, e = Move(c, "RELEASE", 40); e != api.ErrConflict {
		t.Fatal(e)
	}
}
