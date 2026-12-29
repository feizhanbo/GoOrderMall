package api

import (
	"context"
	"errors"
	"time"
)

var ErrMissing = errors.New("order not found")

type Payable struct {
	ID, UserID, Amount   uint64
	No, Currency, Status string
	Deadline             time.Time
}
type PaymentReader interface {
	PaymentOrder(context.Context, uint64, string) (Payable, error)
}

// FundsReader is the read-only reconciliation boundary.
type Funds struct {
	Amount, Paid             uint64
	Currency, Winner, Status string
}
type RefundFunds struct {
	Order, Payment, Status string
	Amount                 uint64
}
type FundsReader interface {
	RefundFunds(context.Context, []string) (map[string]RefundFunds, error)
	Funds(context.Context, []string) (map[string]Funds, error)
}
