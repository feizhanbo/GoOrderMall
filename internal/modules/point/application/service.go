package application

import (
	"context"
	"ordersys/internal/modules/point/api"
	"ordersys/internal/modules/point/infrastructure"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Service struct {
	Store   infrastructure.Store
	Timeout time.Duration
}

var _ api.Assets = Service{}
var token = regexp.MustCompile("^[A-Za-z0-9_./:-]+$")

func valid(k, v string) bool {
	return len(k) <= 32 && len(v) <= 64 && token.MatchString(k) && token.MatchString(v)
}
func (s Service) Account(ctx context.Context, u uint64) (api.Account, error) {
	if u == 0 {
		return api.Account{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Account(ctx, u)
}
func (s Service) Ledgers(ctx context.Context, u uint64, p, size int) (api.Page, error) {
	if u == 0 || p < 1 || p > 2147483647 || size < 1 || size > 100 {
		return api.Page{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Ledgers(ctx, u, p, size)
}
func (s Service) Operation(ctx context.Context, k, v, action string) (api.Entry, error) {
	if !valid(k, v) || !token.MatchString(action) || len(action) > 32 {
		return api.Entry{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Operation(ctx, k, v, action)
}
func (s Service) Grant(ctx context.Context, r api.Request) (api.Entry, error) {
	if r.User == 0 || r.Points <= 0 || !valid(r.Kind, r.Source) || !token.MatchString(r.Key) || len(r.Key) > 128 || strings.TrimSpace(r.Description) == "" || !utf8.ValidString(r.Description) || utf8.RuneCountInString(r.Description) > 512 || len(r.Trace) > 64 || !utf8.ValidString(r.Trace) {
		return api.Entry{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Grant(ctx, r, s.Timeout)
}
