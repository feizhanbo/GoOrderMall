package api

import (
	"context"
	"errors"
	"ordersys/internal/shared/contract"
)

var (
	ErrInvalid  = errors.New("invalid point operation")
	ErrConflict = errors.New("point operation conflict")
	ErrMissing  = errors.New("point operation missing")
	ErrOverflow = errors.New("point overflow")
)

type Account struct {
	Available int64 `json:"available_points"`
	Frozen    int64 `json:"frozen_points"`
	Earned    int64 `json:"total_earned_points"`
	Spent     int64 `json:"total_spent_points"`
}
type Entry struct {
	No          string             `json:"ledger_no"`
	Action      string             `json:"direction"`
	Amount      int64              `json:"amount"`
	Balance     int64              `json:"balance_after"`
	Available   int64              `json:"available_after"`
	Frozen      int64              `json:"frozen_after"`
	Kind        string             `json:"biz_type"`
	Source      string             `json:"biz_no"`
	Description string             `json:"description"`
	At          contract.Timestamp `json:"created_at"`
}
type Page struct {
	Items []Entry `json:"items"`
	Total int64   `json:"total"`
	Page  int     `json:"page"`
	Size  int     `json:"page_size"`
}
type Request struct {
	User                                  uint64
	Kind, Source, Key, Description, Trace string
	Points                                int64
}
type Reader interface {
	Account(context.Context, uint64) (Account, error)
	Ledgers(context.Context, uint64, int, int) (Page, error)
}
type Assets interface {
	Reader
	Freeze(context.Context, uint64, string, int64) (Reservation, error)
	ByOrder(context.Context, string) (Reservation, error)
	Consume(context.Context, string) (Reservation, error)
	Release(context.Context, string) (Reservation, error)
	Grant(context.Context, Request) (Entry, error)
	Operation(context.Context, string, string, string) (Entry, error)
}
type Check struct {
	ID      uint64 `json:"id,string"`
	User    uint64 `json:"user_id,string"`
	Valid   bool
	Version uint64
}
type InspectionReader interface {
	PointPage(context.Context, uint64, int) ([]Check, error)
}
