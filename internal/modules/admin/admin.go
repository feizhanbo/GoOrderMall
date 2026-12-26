// Package admin composes adapters for entrypoints; other modules depend on admin/api.
package admin

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/admin/application"
	"ordersys/internal/modules/admin/infrastructure"
	risk "ordersys/internal/modules/risk/api"
	"time"
)

func New(ctx context.Context, db *sql.DB, key []byte, r risk.Service, timeout time.Duration) (api.Service, error) {
	if db == nil {
		return nil, errors.New("administrator database required")
	}
	codec, e := infrastructure.NewTokens(key)
	if e != nil {
		return nil, e
	}
	return application.New(ctx, infrastructure.Store{DB: db}, codec, r, timeout)
}
