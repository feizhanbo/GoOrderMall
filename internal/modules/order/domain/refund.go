package domain

import (
	"ordersys/internal/shared/contract"
	"sort"
	"strings"
	"unicode/utf8"
)

type RefundLine struct {
	ID     uint64 `json:"order_item_id,string"`
	Qty    uint64 `json:"quantity"`
	Amount uint64 `json:"amount"`
	Price  uint64 `json:"-"`
}
type Apply struct {
	Type   string       `json:"refund_type"`
	Reason string       `json:"reason"`
	Items  []RefundLine `json:"items,omitempty"`
}

func (a Apply) Validate() error {
	if strings.TrimSpace(a.Reason) == "" || utf8.RuneCountInString(a.Reason) > 500 {
		return Invalid
	}
	if a.Type == "FULL" && a.Items == nil {
		return nil
	}
	if a.Type != "PARTIAL" || len(a.Items) < 1 || len(a.Items) > 200 {
		return Invalid
	}
	sort.Slice(a.Items, func(i, j int) bool { return a.Items[i].ID < a.Items[j].ID })
	for i, x := range a.Items {
		if x.ID == 0 || x.Amount != 0 || x.Qty == 0 || x.Qty > 999 || i > 0 && x.ID == a.Items[i-1].ID {
			return Invalid
		}
	}
	return nil
}

type Balance struct{ ID, Qty, Price uint64 }

func (a Apply) Price(lines []Balance, left uint64) ([]RefundLine, uint64, error) {
	return a.PriceAllocated(lines, left, nil)
}
func (a Apply) PriceAllocated(lines []Balance, left uint64, alloc map[uint64]Allocation) ([]RefundLine, uint64, error) {
	var items []RefundLine
	var total uint64
	want := map[uint64]uint64{}
	for _, x := range a.Items {
		want[x.ID] = x.Qty
	}
	for _, l := range lines {
		n := want[l.ID]
		if a.Type == "FULL" {
			n = l.Qty
		}
		if n == 0 {
			continue
		}
		amount, e := contract.Multiply(n, l.Price)
		if n > l.Qty || e != nil || amount == 0 {
			return nil, 0, Fail("REFUND_AMOUNT_EXCEEDED")
		}
		if x, ok := alloc[l.ID]; ok {
			if x.Quantity == 0 || x.Returned+n > x.Quantity {
				return nil, 0, ErrUncertain
			}
			points := x.Prefix(x.Returned+n) - x.Prefix(x.Returned)
			if points > amount/100 {
				return nil, 0, ErrUncertain
			}
			amount -= 100 * points
		}
		if amount > left-total {
			return nil, 0, Fail("REFUND_AMOUNT_EXCEEDED")
		}
		total += amount
		items = append(items, RefundLine{l.ID, n, amount, l.Price})
		delete(want, l.ID)
	}
	if len(want) > 0 || len(items) == 0 || a.Type == "FULL" && total != left {
		return nil, 0, Fail("REFUND_AMOUNT_EXCEEDED")
	}
	return items, total, nil
}
