// Package api exposes owned selections without pricing or inventory promises.
package api

import (
	"context"
	"errors"
)

var (
	ErrInvalid = errors.New("invalid cart request")
	ErrMissing = errors.New("cart item not found")
)

type Item struct {
	Version  uint64 `json:"-"`
	ID       uint64 `json:"item_id,string"`
	SKUID    uint64 `json:"sku_id,string"`
	Quantity int    `json:"quantity"`
	Selected bool   `json:"selected"`
}
type Service interface {
	// GetSelection preserves input order and selection flags. Errors never return partial results.
	GetSelection(ctx context.Context, userID uint64, itemIDs []uint64) ([]Item, error)
}

type Cleanup interface {
	RemovePurchased(context.Context, uint64, map[uint64]uint64) error
}
