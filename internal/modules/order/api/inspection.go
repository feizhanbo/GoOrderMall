package api

import "context"

type OrderCheck struct {
	Funds
	ID                      uint64 `json:"order_id,string"`
	Refunded, Held, Settled uint64
	No                      string
	AgeMS                   int64
}
type InspectionReader interface {
	OrderPage(context.Context, uint64, int) ([]OrderCheck, error)
}
