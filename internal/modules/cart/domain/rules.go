package domain

import (
	"errors"
	"ordersys/internal/modules/cart/api"
)

const MaxKinds = 200
const MaxQuantity = 999

var (
	ErrLimit       = errors.New("cart limit exceeded")
	ErrUnavailable = errors.New("product unavailable")
)

func Valid(q int) bool { return q >= 1 && q <= MaxQuantity }
func Add(items []api.Item, sku uint64, q int) (api.Item, error) {
	if sku == 0 || !Valid(q) {
		return api.Item{}, api.ErrInvalid
	}
	for _, v := range items {
		if v.SKUID == sku {
			if v.Quantity > MaxQuantity-q {
				return api.Item{}, ErrLimit
			}
			v.Quantity += q
			return v, nil
		}
	}
	if len(items) >= MaxKinds {
		return api.Item{}, ErrLimit
	}
	return api.Item{SKUID: sku, Quantity: q, Selected: true}, nil
}
func ValidateIDs(ids []uint64) error {
	if len(ids) == 0 || len(ids) > MaxKinds {
		return api.ErrInvalid
	}
	seen := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 || seen[id] {
			return api.ErrInvalid
		}
		seen[id] = true
	}
	return nil
}
func Select(items []api.Item, ids []uint64) ([]api.Item, error) {
	index := make(map[uint64]api.Item, len(items))
	for _, v := range items {
		index[v.ID] = v
	}
	out := make([]api.Item, 0, len(ids))
	for _, id := range ids {
		v, ok := index[id]
		if !ok {
			return nil, api.ErrMissing
		}
		out = append(out, v)
	}
	return out, nil
}
