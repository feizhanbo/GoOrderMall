package domain

import (
	"math"
	"testing"
)

func TestBoundary(t *testing.T) {
	for _, n := range []int{0, 1, 200, 201} {
		for _, q := range []uint64{0, 1, 999, 1000} {
			r := Request{Address: 1, Type: "NORMAL", Quote: "q", Items: make([]Buy, n)}
			for i := range r.Items {
				r.Items[i] = Buy{uint64(i + 1), q}
			}
			for _, create := range []bool{true, false} {
				if (r.Normalize(create) == nil) != (n > 0 && n <= 200 && q > 0 && q <= 999) {
					t.Fatal(n, q)
				}
			}
		}
	}
	a := Snapshot{Line: Line{Buy: Buy{1, 1}, Price: 100}}
	b := a
	b.SKU = 2
	old := []Snapshot{a, b}
	a.Price = 120
	b.Price = 80
	if e := Compare(old, []Snapshot{a, b}); e == nil || e.Error() != "PRICE_INCREASED" {
		t.Fatal(e)
	}
	a.Price = math.MaxUint64
	if _, e := Price([]Snapshot{a, b}); e == nil {
		t.Fatal("sum overflow")
	}
	a.Quantity = 2
	if _, e := Price([]Snapshot{a}); e == nil {
		t.Fatal("multiplication overflow")
	}
	a.Price = 0
	if _, e := Price([]Snapshot{a}); e == nil {
		t.Fatal("zero")
	}
}
