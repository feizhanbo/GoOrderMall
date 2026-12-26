// Package user composes adapters for entrypoints; other modules depend on user/api.
package user

import (
	"context"
	"database/sql"
	"errors"
	risk "ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/user/api"
	"ordersys/internal/modules/user/application"
	"ordersys/internal/modules/user/infrastructure"
	"time"
)

func New(ctx context.Context, db *sql.DB, key []byte, r risk.Service, timeout time.Duration) (api.Service, error) {
	if db == nil {
		return nil, errors.New("user database required")
	}
	codec, e := infrastructure.NewTokens(key)
	if e != nil {
		return nil, e
	}
	return application.New(ctx, infrastructure.Store{DB: db}, codec, r, timeout)
}
