package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"ordersys/internal/platform/tasks"
	"time"
)

const TaskType = "product.detail.evict"

type Cache struct {
	Client *redis.Client
	Prefix string
	Warn   func(string, uint64)
}
type Key struct{ ID, Version uint64 }

func (c Cache) name(k Key) string { return fmt.Sprintf("%sdetail:%d:v%d", c.Prefix, k.ID, k.Version) }

type entry struct {
	Version uint64
	Item    Summary
}

func (c Cache) Get(ctx context.Context, k Key) *Summary {
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	b, e := c.Client.Get(ctx, c.name(k)).Bytes()
	if e == redis.Nil {
		return nil
	}
	var v entry
	if e != nil || json.Unmarshal(b, &v) != nil || v.Version != k.Version || v.Item.ID != k.ID || v.Item.Status != "ON_SALE" || v.Item.No == "" || !v.Item.Info.Valid() {
		c.Warn("invalid or unavailable product cache", k.ID)
		return nil
	}
	v.Item.Version = v.Version
	return &v.Item
}
func (c Cache) Put(ctx context.Context, v Summary) {
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	b, e := json.Marshal(entry{v.Version, v})
	if e != nil || c.Client.Set(ctx, c.name(Key{v.ID, v.Version}), b, 10*time.Minute).Err() != nil {
		c.Warn("product cache fill failed", v.ID)
	}
}
func (c Cache) Delete(ctx context.Context, k Key) error {
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	return c.Client.Del(ctx, c.name(k)).Err()
}
func (c Cache) Registration() tasks.Registration {
	return tasks.Registration{Type: TaskType, Handler: func(ctx context.Context, t tasks.Task) error {
		var k Key
		if e := json.Unmarshal(t.Payload, &k); e != nil || k.ID == 0 || k.Version == 0 {
			return tasks.Permanent(fmt.Errorf("invalid eviction task"))
		}
		return tasks.Retryable(c.Delete(ctx, k))
	}}
}
