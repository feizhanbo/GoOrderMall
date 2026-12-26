package redis

import (
	"context"
	"errors"
	client "github.com/redis/go-redis/v9"
	"ordersys/internal/config"
	"strconv"
	"strings"
)

func Open(ctx context.Context, c config.Redis) (*client.Client, error) {
	r := client.NewClient(&client.Options{Addr: c.Addr, Password: c.Password, DB: c.DB, Protocol: 2, PoolSize: c.PoolSize, DialTimeout: c.DialTimeout, ReadTimeout: c.ReadTimeout, WriteTimeout: c.WriteTimeout, ContextTimeoutEnabled: true, MaxRetries: -1})
	if err := r.Ping(ctx).Err(); err != nil {
		r.Close()
		return nil, errors.New("redis connection check failed")
	}
	info, err := r.Info(ctx, "server").Result()
	if err != nil {
		r.Close()
		return nil, errors.New("redis version check failed")
	}
	if !SupportedVersion(info) {
		r.Close()
		return nil, errors.New("redis requires version 5.0.14 or greater")
	}
	return r, nil
}
func SupportedVersion(info string) bool {
	for _, line := range strings.Split(info, "\n") {
		if !strings.HasPrefix(line, "redis_version:") {
			continue
		}
		parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "redis_version:")), ".")
		if len(parts) != 3 {
			return false
		}
		var v [3]int
		for i, p := range parts {
			n, e := strconv.Atoi(p)
			if e != nil || n < 0 {
				return false
			}
			v[i] = n
		}
		return v[0] > 5 || (v[0] == 5 && (v[1] > 0 || (v[1] == 0 && v[2] >= 14)))
	}
	return false
}
