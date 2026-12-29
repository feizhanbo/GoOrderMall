package api

import "context"

type StockCheck struct {
	Stock
	ID               uint64 `json:"stock_id,string"`
	Version, Entries uint64
	Ledger           string
	Valid            bool
}
type InspectionReader interface {
	InventoryPage(context.Context, uint64, int) ([]StockCheck, error)
}
