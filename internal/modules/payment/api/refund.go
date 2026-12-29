package api

import (
	"context"
	"ordersys/internal/shared/contract"
	"time"
)

type RefundRequest struct {
	No, Order, Payment, Key, Reason string
	User, Amount                    uint64
	Digest                          []byte
}
type RefundFact struct {
	No       string              `json:"refund_no"`
	Payment  string              `json:"payment_no"`
	Order    string              `json:"order_no"`
	Kind     string              `json:"refund_kind"`
	Trade    string              `json:"channel_trade_no"`
	Currency string              `json:"currency"`
	Amount   uint64              `json:"refund_amount"`
	At       *contract.Timestamp `json:"succeeded_at,omitempty"`
}
type RefundResult struct {
	RefundFact
	Status, Failure string
	Failed, Created time.Time
}
type Refunds interface {
	CreateRefund(context.Context, RefundRequest) error
	GetRefund(context.Context, string) (RefundResult, error)
}
