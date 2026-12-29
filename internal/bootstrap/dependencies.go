package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	redisclient "github.com/redis/go-redis/v9"
	"ordersys/internal/config"
	mysqlplatform "ordersys/internal/platform/mysql"
	"ordersys/internal/platform/rabbitmq"
	redisplatform "ordersys/internal/platform/redis"
	"sync"
	"time"
)

type dependencies struct {
	redis    *redisclient.Client
	db       *sql.DB
	checks   []func(context.Context) error
	closers  []func() error
	once     sync.Once
	closeErr error
}

func openDependencies(ctx context.Context, c config.Config) (*dependencies, error) {
	d := &dependencies{}
	startup, cancel := context.WithTimeout(ctx, c.DependencyTimeout)
	defer cancel()
	if c.MySQL.Enabled {
		open := mysqlplatform.Open
		if c.Seckill.Admission {
			open = mysqlplatform.OpenText
		}
		db, err := open(startup, c.MySQL)
		if err != nil {
			d.Close()
			return nil, err
		}
		d.db = db.DB
		d.closers = append(d.closers, db.Close)
		d.checks = append(d.checks, db.PingContext)
	}
	if c.Redis.Enabled {
		r, err := redisplatform.Open(startup, c.Redis)
		if err != nil {
			d.Close()
			return nil, err
		}
		d.closers = append(d.closers, r.Close)
		d.redis = r
		d.checks = append(d.checks, func(ctx context.Context) error { return r.Ping(ctx).Err() })
	}
	if c.RabbitMQ.Enabled {
		client := rabbitmq.Client{URL: c.RabbitMQ.URL, Exchange: c.RabbitMQ.Exchange, Timeout: c.RabbitMQ.Timeout}
		d.checks = append(d.checks, client.Check)
	}
	return d, nil
}
func (d *dependencies) Check(ctx context.Context, timeout time.Duration) error {
	if len(d.checks) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, check := range d.checks {
		if err := check(ctx); err != nil {
			return errors.New("required dependency unavailable")
		}
	}
	return ctx.Err()
}
func (d *dependencies) Close() error {
	d.once.Do(func() {
		for i := len(d.closers) - 1; i >= 0; i-- {
			d.closeErr = errors.Join(d.closeErr, d.closers[i]())
		}
	})
	return d.closeErr
}
