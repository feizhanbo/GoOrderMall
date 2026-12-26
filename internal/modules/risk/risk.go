// Package risk provides composition for entrypoints; business consumers import api only.
package risk

import (
	"context"
	"database/sql"
	"errors"
	redis "github.com/redis/go-redis/v9"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/risk/application"
	"ordersys/internal/modules/risk/infrastructure"
	"regexp"
	"time"
)

func New(ctx context.Context, db *sql.DB, r *redis.Client, secret []byte, prefix string, timeout time.Duration, log application.Logger) (api.Service, error) {
	if db == nil || r == nil || r.Options().MaxRetries != 0 || !regexp.MustCompile(`^[A-Za-z0-9:_-]{1,80}:$`).MatchString(prefix) {
		return nil, errors.New("invalid risk storage configuration")
	}
	return application.New(ctx, infrastructure.Store{DB: db}, infrastructure.Counter{Client: r, Prefix: prefix}, secret, timeout, log)
}
