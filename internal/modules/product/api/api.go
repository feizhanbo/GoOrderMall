package api

import "context"

type SKUView struct {
	CategoryID, MarketPrice                      uint64
	ProductStatus, SKUStatus, SKUCode            string
	Subtitle, Description                        *string
	WeightGram                                   *uint32
	Images                                       []string
	ProductID, SKUID                             uint64
	SPUNo, SKUNo, ProductName, SKUName, Currency string
	Attributes                                   map[string]string
	MainImage                                    *string
	SalePrice                                    uint64
	Available                                    bool
}

// Missing and deleted IDs are absent. includeUnavailable retains disabled and offline items.
type Service interface {
	GetSKUViews(ctx context.Context, skuIDs []uint64, includeUnavailable bool) (map[uint64]SKUView, error)
}
