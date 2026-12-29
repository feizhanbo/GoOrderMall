package domain

import (
	"math"
	"testing"
)

func TestRefundBounds(t *testing.T) {
	a := Apply{Type: "PARTIAL", Reason: "r", Items: []RefundLine{{ID: 1, Qty: 2}, {ID: 1, Qty: 2}}}
	if a.Validate() == nil {
		t.Fatal("duplicate")
	}
	a.Items[1].ID = 2
	if a.Validate() != nil {
		t.Fatal("invalid")
	}
	lines := []Balance{{1, 2, 7}, {2, 3, 10}}
	if _, v, e := a.Price(lines, 44); e != nil || v != 34 {
		t.Fatal(v, e)
	}
	lines[0].Price = math.MaxUint64
	if _, _, e := a.Price(lines, math.MaxUint64); e == nil {
		t.Fatal("overflow")
	}
}
