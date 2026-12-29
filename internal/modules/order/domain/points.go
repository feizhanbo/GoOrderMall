package domain

import (
	"math/bits"
	"sort"
)

// Deduct groups identical units. Within a SKU the lowest unit indices win ties.
func Deduct(q *Quote, xs []Snapshot, points uint64) error {
	if points == 0 {
		return nil
	}
	if points > q.Goods/500 {
		return Fail("POINT_LIMIT")
	}
	type share struct {
		i             int
		rem, capacity uint64
	}
	var shares []share
	left := points
	for i, x := range xs {
		hi, lo := bits.Mul64(points, x.Price)
		n, r := bits.Div64(hi, lo, q.Goods)
		xs[i].Deduction = n * x.Quantity * 100
		left -= n * x.Quantity
		shares = append(shares, share{i, r, x.Price/100 - n})
	}
	sort.Slice(shares, func(i, j int) bool {
		a, b := shares[i], shares[j]
		if a.rem == b.rem {
			return xs[a.i].SKU < xs[b.i].SKU
		}
		return a.rem > b.rem
	})
	for left > 0 {
		before := left
		for i, v := range shares {
			if v.capacity == 0 {
				continue
			}
			x := &xs[v.i]
			n := x.Quantity
			if n > left {
				n = left
			}
			x.Deduction += n * 100
			left -= n
			shares[i].capacity--
			if left == 0 {
				break
			}
		}
		if before == left {
			return Fail("POINT_LIMIT")
		}
	}
	q.Used = points
	q.Points = points * 100
	q.Payable = q.Goods - q.Points
	return nil
}

type Allocation struct{ Quantity, Returned, Points uint64 }

func (x Allocation) Prefix(n uint64) uint64 {
	extra := x.Points % x.Quantity
	if extra > n {
		extra = n
	}
	return n*(x.Points/x.Quantity) + extra
}
