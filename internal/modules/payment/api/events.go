package api

import (
	"context"
	"ordersys/internal/shared/contract"
)

type Succeeded struct {
	Order    string             `json:"order_no"`
	Payment  string             `json:"payment_no"`
	Trade    string             `json:"channel_trade_no"`
	Amount   uint64             `json:"amount"`
	Currency string             `json:"currency"`
	Paid     contract.Timestamp `json:"paid_at"`
}
type TradeReader interface {
	Winner(context.Context, Succeeded) (bool, error)
}
