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
