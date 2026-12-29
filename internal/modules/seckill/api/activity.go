package api

import (
	"errors"
	"ordersys/internal/shared/contract"
)

var (
	ErrVersion     = errors.New("seckill version conflict")
	ErrState       = errors.New("seckill state conflict")
	ErrSKU         = errors.New("sku not available")
	ErrAmount      = errors.New("seckill amount overflow")
	ErrIdempotency = errors.New("seckill idempotency conflict")
)

const (
	Create     = "seckill.create"
	Edit       = "seckill.edit"
	AddSession = "seckill.session"
	Publish    = "seckill.publish"
	Disable    = "seckill.disable"
)

type Item struct {
	SKU      uint64 `json:"sku_id,string"`
	Price    uint64 `json:"seckill_price"`
	Quantity uint64 `json:"planned_quota"`
	Limit    uint32 `json:"per_user_limit"`
}
type Window struct {
	Start contract.Timestamp `json:"start_at"`
	End   contract.Timestamp `json:"end_at"`
}
type Activity struct {
	ID      uint64 `json:"activity_id,string"`
	No      string `json:"activity_no"`
	Name    string `json:"name"`
	Version uint64 `json:"version,string"`
	Status  string `json:"status"`
	Window
	Task      string `json:"-"`
	Published bool   `json:"-"`
}
type Session struct {
	ID         uint64 `json:"session_id,string"`
	ActivityID uint64 `json:"activity_id,string"`
	Version    uint64 `json:"session_version,string"`
	Window
	Status  string `json:"status"`
	Items   []Item `json:"items"`
	Epoch   uint64 `json:"-"`
	Enabled bool   `json:"-"`
}
type Detail struct {
	Activity
	Sessions []Session `json:"sessions"`
}
type Command struct {
	ActivityID uint64 `json:"activity_id,string"`
	Version    uint64 `json:"version,string"`
	ActivityNo string `json:"activity_no"`
	SessionNo  string `json:"session_no"`
	Name       string `json:"name"`
	Window
	Items  []Item `json:"items"`
	Reason string `json:"reason"`
}
type Actor struct {
	ID                  uint64
	Key, Request, Trace string
}
type Receipt struct {
	ActivityID uint64 `json:"activity_id,string"`
	Task       string `json:"task_no"`
	Accepted   bool   `json:"accepted"`
}
type Job struct {
	ID      uint64 `json:"activity_id,string"`
	Version uint64 `json:"version,string"`
}
