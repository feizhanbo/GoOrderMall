// Package api exposes ordinary stock operations to trusted application callers.
package api

import (
	"context"
	"errors"
	"ordersys/internal/shared/contract"
	"time"
)

const (
	ReleaseRoutingKey = "inventory.reservation.released.v1"
	DefaultWarehouse  = "DEFAULT"
	Normal            = "NORMAL"
	Reserved          = "RESERVED"
	Confirmed         = "CONFIRMED"
	Released          = "RELEASED"
)

var (
	ErrInvalid      = errors.New("invalid inventory request")
	ErrInsufficient = errors.New("insufficient available stock")
	ErrConflict     = errors.New("inventory business key conflict")
	ErrTerminal     = errors.New("reservation already finalized differently")
	ErrMissing      = errors.New("inventory record not found")
	ErrOverflow     = errors.New("inventory overflow")
)

type Stock struct {
	SKU       uint64 `json:"sku_id,string"`
	Warehouse string `json:"warehouse_code"`
	Total     uint64 `json:"total_stock"`
	Available uint64 `json:"available_stock"`
	Reserved  uint64 `json:"reserved_stock"`
	Locked    uint64 `json:"seckill_locked_stock"`
	Sold      uint64 `json:"sold_stock"`
}
type Line struct {
	SKU       uint64 `json:"sku_id,string"`
	Warehouse string `json:"warehouse_code"`
	Quantity  uint64 `json:"quantity"`
}
type ReserveRequest struct {
	BizType, BizNo string
	UserID         uint64
	Items          []Line
	ExpireAt       *time.Time
}
type Reservation struct {
	No     string `json:"reservation_no"`
	BizNo  string `json:"order_no"`
	Status string `json:"status"`
	Items  []Line `json:"items"`
}
type Service interface {
	GetStock(context.Context, uint64) (Stock, error)
	Reserve(context.Context, ReserveRequest) (Reservation, error)
	GetReservation(ctx context.Context, bizType, bizNo string) (Reservation, error)
	Confirm(ctx context.Context, reservationNo string) error
	Release(ctx context.Context, reservationNo string) error
}
type Change struct {
	SKU       uint64 `json:"sku_id,string"`
	Warehouse string `json:"warehouse_code"`
	Delta     int64  `json:"delta"`
}
type Adjustment struct {
	No     string   `json:"adjustment_no"`
	Reason string   `json:"reason"`
	Items  []Change `json:"items"`
}
type Actor struct {
	AdminID            uint64
	RequestID, TraceID string
}
type Filter struct {
	Page, PageSize uint64
	SKU            uint64
	Order          string
}
type Management interface {
	Adjust(context.Context, Actor, Adjustment) (created bool, err error)
	Stocks(context.Context, Filter) (contract.Page[Stock], error)
	Reservations(context.Context, Filter) (contract.Page[Reservation], error)
}
