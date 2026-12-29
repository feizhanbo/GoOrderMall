package domain

import (
	"math"
	"testing"
)

func TestPointSplit(t *testing.T) {
	for _, v := range []struct {
		p, n, use, first uint64
		bad              bool
	}{{499, 1, 1, 0, true}, {500, 1, 1, 1, false}, {50, 10, 1, 0, true}, {100, 5, 1, 1, false}, {math.MaxUint64, 1, math.MaxUint64 / 500, math.MaxUint64 / 500, false}} {
		xs := []Snapshot{{Line: Line{Buy: Buy{SKU: 1, Quantity: v.n}, Price: v.p}}}
		q, _ := Price(xs)
		e := Deduct(&q, xs, v.use)
		if (e != nil) != v.bad {
			t.Fatal(v, e)
		}
		if e == nil {
			a := Allocation{v.n, 0, xs[0].Deduction / 100}
			if a.Prefix(1) != v.first || a.Prefix(v.n) != v.use || q.Payable != q.Goods-v.use*100 {
				t.Fatal(v, q)
			}
		}
	}
	xs := []Snapshot{{Line: Line{Buy: Buy{SKU: 1, Quantity: 1}, Price: 301}}, {Line: Line{Buy: Buy{SKU: 2, Quantity: 1}, Price: 699}}}
	q, _ := Price(xs)
	if e := Deduct(&q, xs, 2); e != nil || xs[0].Deduction != 100 || xs[1].Deduction != 100 {
		t.Fatal(xs, e)
	}
}

func TestRefundUnitOrder(t *testing.T) {
	a := Apply{Type: "PARTIAL", Items: []RefundLine{{ID: 1, Qty: 1}}}
	for i, want := range []uint64{900, 900, 1000} {
		lines := []Balance{{1, uint64(3 - i), 1000}}
		_, cash, e := a.PriceAllocated(lines, 2800, map[uint64]Allocation{1: {3, uint64(i), 2}})
		if e != nil || cash != want {
			t.Fatal(i, cash, e)
		}
	}
}
