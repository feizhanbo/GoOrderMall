package domain

import (
	"ordersys/internal/modules/level/api"
	"testing"
)

func TestThreshold(t *testing.T) {
	v := api.Rules{Version: "1", Rules: []api.Rule{{Code: "BASIC", Name: "a", Weight: 1}, {Code: "SILVER", Name: "b", Weight: 2, Minimum: 1000}, {Code: "GOLD", Name: "c", Weight: 3, Minimum: 5000}, {Code: "PLATINUM", Name: "d", Weight: 4, Minimum: 10000}}}
	if !Valid(v.Rules) || Match(v, 99999).Next.Remaining != 1 || Match(v, 100000).Weight != 2 || Match(v, 1000000).Next != nil {
		t.Fatal(v)
	}
	v.Rules[1].Minimum = 0
	if Valid(v.Rules) {
		t.Fatal("tie")
	}
}
