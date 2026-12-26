package domain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"ordersys/internal/modules/payment/api"
	"time"
)

type Fault string

func (f Fault) Error() string { return string(f) }

const (
	Missing  Fault = "RESOURCE_NOT_FOUND"
	Conflict Fault = "ORDER_STATUS_CONFLICT"
	Reused   Fault = "IDEMPOTENCY_CONFLICT"
	Invalid  Fault = "VALIDATION_ERROR"
)

func Now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }
func Number() (string, error) {
	var b [16]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}

type Record struct {
	api.Payment
	ID, User       uint64
	Request, Token string
	Closing        bool
}
type Fact struct {
	Next                                         time.Time
	Status, Request, Payment, Order, Environment string
	Amount                                       uint64
	At                                           time.Time
	Trades                                       []string
}
type Channel interface {
	Create(context.Context, Record) (Fact, error)
	Query(context.Context, Record) (Fact, error)
	Close(context.Context, Record) (Fact, error)
}

func Next(start, now time.Time) time.Time {
	for _, step := range []struct{ end, delay time.Duration }{{time.Minute, 5 * time.Second}, {5 * time.Minute, 30 * time.Second}, {30 * time.Minute, 2 * time.Minute}} {
		end := start.Add(step.end)
		if now.Before(end) {
			next := now.Add(step.delay)
			if next.After(end) {
				return end
			}
			return next
		}
	}
	return now.Add(5 * time.Minute)
}
func (r Record) View() api.Payment {
	p := r.Payment
	if !r.Closing && p.Status == "PROCESSING" && Now().Before(p.Expires.Time) {
		p.Payload = &api.Payload{Type: "MOCK", Value: "mock:" + r.Request}
	}
	return p
}
func Terminal(s string) bool { return s == "FAILED" || s == "CLOSED" || s == "SUCCEEDED" }
