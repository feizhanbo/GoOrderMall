// Package api exposes administrator use cases without storage or transport dependencies.
package api

import (
	"context"
	"ordersys/internal/shared/contract"
	"time"
)

type Admin struct {
	ID       contract.ID `json:"admin_id"`
	Username string      `json:"username"`
	Roles    []string    `json:"roles"`
}
type Credentials struct {
	Account  string `json:"account"`
	Password string `json:"password"`
}
type Tokens struct {
	AccessToken      string             `json:"access_token"`
	RefreshToken     string             `json:"refresh_token"`
	TokenType        string             `json:"token_type"`
	ExpiresIn        int64              `json:"expires_in"`
	SessionExpiresAt contract.Timestamp `json:"session_expires_at"`
	Admin            Admin              `json:"admin"`
}
type Meta struct{ IP, RequestID, TraceID string }
type Identity struct{ AdminID, SessionID uint64 }
type Fault struct {
	Code       string
	RetryAfter time.Duration
	Cause      error
}

func (e *Fault) Error() string { return e.Code }
func (e *Fault) Unwrap() error { return e.Cause }
func Fail(code string) *Fault  { return &Fault{Code: code} }

type Change struct {
	Operation   string
	RequestID   string
	Credentials Credentials
	TargetID    uint64
	Roles       []string
	Status      string
}
type Service interface {
	Manage(context.Context, string, Change) (Admin, error)

	Login(context.Context, Credentials, Meta) (Tokens, error)
	Refresh(context.Context, string, Meta) (Tokens, error)
	ResolveSession(context.Context, string) (Identity, error)
	Logout(context.Context, Identity) error
	Authorize(context.Context, Identity, string) error
}
