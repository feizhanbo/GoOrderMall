// Package api is the only business-facing risk contract. Inputs come from trusted entrypoints.
package api

import (
	"context"
	"time"
)

type Input struct {
	Scene      string // REGISTER, LOGIN, REFRESH, ORDER_CREATE, SECKILL
	SessionID  uint64
	RequestKey string
	Realm      string // USER, ADMIN
	Account    string // LOGIN only; normalized by risk as well
	IP         string
	UserID     uint64 // trusted user identity only, never an administrator ID
	DeviceID   string // trusted device identity; never an arbitrary client header
	RequestID  string
	TraceID    string
}
type Attempt struct {
	ID    string
	Input Input
}
type Decision struct {
	Code       string
	RetryAfter time.Duration
	Attempt    Attempt
}

func (d Decision) Allowed() bool { return d.Code == "" }

type Service interface {
	Check(context.Context, Input) (Decision, error)
	RecordPasswordResult(context.Context, Attempt, bool) (Decision, error)
}
type Error string

func (e Error) Error() string { return string(e) }

const InvalidInput Error = "VALIDATION_ERROR"
const Unavailable Error = "SYSTEM_BUSY"
