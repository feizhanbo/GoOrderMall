// Package api exposes durable purchase limits to trusted callers.
package api

import (
	"context"
	"errors"
)

const (
	Held      = "HELD"
	Purchased = "PURCHASED"
	Released  = "RELEASED"
)

var (
	ErrInvalid  = errors.New("invalid seckill limit request")
	ErrConflict = errors.New("seckill limit key conflict")
	ErrExceeded = errors.New("seckill limit exceeded")
	ErrMissing  = errors.New("seckill limit not found")
	ErrTerminal = errors.New("seckill limit already finalized differently")
)

type LimitKey struct{ SessionID, SKU, UserID uint64 }
type Hold struct {
	LimitKey
	RequestNo       string
	Quantity, Limit uint32
}
type Operation struct {
	Hold
	OrderNo, Status string
	Version         uint64
}
type Balance struct{ Limit, Reserved, Purchased uint32 }
type Limits interface {
	HoldLimit(context.Context, Hold) (Operation, error)
	PurchaseLimit(ctx context.Context, requestNo, orderNo string) (Operation, error)
	ReleaseLimit(ctx context.Context, requestNo, orderNo string) (Operation, error)
	QueryLimit(context.Context, string) (Operation, error)
	QueryBalance(context.Context, LimitKey) (Balance, error)
}
