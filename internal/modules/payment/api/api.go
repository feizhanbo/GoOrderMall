package api

import (
	"context"
	"ordersys/internal/shared/contract"
)

type Payload struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}
type Payment struct {
	No       string             `json:"payment_no"`
	Order    string             `json:"order_no"`
	Status   string             `json:"status"`
	Amount   uint64             `json:"amount"`
	Currency string             `json:"currency"`
	Expires  contract.Timestamp `json:"expires_at"`
	Payload  *Payload           `json:"payment_payload,omitempty"`
}
type Service interface {
	Create(context.Context, uint64, string, string) (Payment, int, error)
	Get(context.Context, uint64, string) (Payment, error)
	List(context.Context, uint64, string, uint64, uint64) (contract.Page[Payment], error)
	// An error or INIT/UNKNOWN/PROCESSING must never authorize stock release.
	CloseAndQuery(context.Context, string) (Payment, error)
}
