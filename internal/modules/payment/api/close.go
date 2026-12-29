package api

import "context"

type Settlement struct {
	Status  string
	Charges []Succeeded
}
type Closing interface {
	TradeReader
	Settle(context.Context, string) (Settlement, error)
	RegisterReversal(ctx context.Context, order, payment, trade string) (string, error)
}
