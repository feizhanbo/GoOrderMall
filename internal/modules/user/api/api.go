// Package api exposes user use cases without storage or transport dependencies.
package api

import (
	"context"
	"ordersys/internal/shared/contract"
	"time"
)

type User struct {
	ID        contract.ID `json:"user_id"`
	Username  string      `json:"username"`
	Nickname  *string     `json:"nickname"`
	AvatarURL *string     `json:"avatar_url"`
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
	User             User               `json:"user"`
}
type Meta struct{ IP, RequestID, TraceID string }
type Patch struct {
	NicknameSet, AvatarSet bool
	Nickname, AvatarURL    *string
}
type Identity struct{ UserID, SessionID uint64 }
type Fault struct {
	Code       string
	RetryAfter time.Duration
	Cause      error
}

func (e *Fault) Error() string { return e.Code }
func (e *Fault) Unwrap() error { return e.Cause }
func Fail(code string) *Fault  { return &Fault{Code: code} }

type Service interface {
	Addresses
	Register(context.Context, Credentials, Meta) (User, error)
	Login(context.Context, Credentials, Meta) (Tokens, error)
	Refresh(context.Context, string, Meta) (Tokens, error)
	ResolveSession(context.Context, string) (Identity, error)
	Logout(context.Context, Identity) error
	Profile(context.Context, Identity) (User, error)
	UpdateProfile(context.Context, Identity, Patch) (User, error)
	// SetStatus is for trusted application orchestration only, not a public HTTP endpoint.
	SetStatus(context.Context, uint64, string) error
}
