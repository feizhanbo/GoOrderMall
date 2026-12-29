package infrastructure

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/seckill/api"
	"strconv"
	"time"
)

type Cache struct {
	Client redis.UniversalClient
	Prefix string
}

func (c Cache) Key(v api.Session) string { return fmt.Sprintf("%s{%d}:%d", c.Prefix, v.ID, v.Epoch) }

// Fresh epochs have no user holds. Never overwrite or reset a live counter.
// A tombstone fences a delayed publisher after an unpublished cancellation.
const prepare = `
if redis.call('EXISTS',KEYS[1]) == 0 then
 for i=1,#ARGV,2 do redis.call('HSET',KEYS[1],ARGV[i],ARGV[i+1]) end
end
if redis.call('HLEN',KEYS[1])*2 ~= #ARGV then return 0 end
for i=1,#ARGV,2 do
 if redis.call('HGET',KEYS[1],ARGV[i]) ~= ARGV[i+1] then return 0 end
end
return 1`

func (c Cache) Stage(ctx context.Context, a api.Activity, v api.Session, quotas []inv.Quota, verify bool) error {
	str := func(n uint64) string { return strconv.FormatUint(n, 10) }
	args := []any{"activity", str(a.ID), "activity_version", str(a.Version), "session", str(v.ID), "version", str(v.Version), "epoch", str(v.Epoch), "start", v.Start.UnixMilli(), "end", v.End.UnixMilli(), "activity_start", a.Start.UnixMilli(), "activity_end", a.End.UnixMilli(), "state", "READY", "users", "0"}
	for i, x := range v.Items {
		key := str(x.SKU) + ":"
		args = append(args, key+"price", str(x.Price), key+"available", str(quotas[i].Available), key+"limit", str(uint64(x.Limit)), key+"quota_version", str(quotas[i].Version))
	}
	script := prepare
	if verify {
		script = "if redis.call('EXISTS',KEYS[1]) == 0 then return 0 end\n" + prepare
	}
	n, e := c.Client.Eval(ctx, script, []string{c.Key(v)}, args...).Int()
	if e != nil {
		return e
	}
	if n != 1 {
		return api.ErrVersion
	}
	return nil
}
func (c Cache) Cancel(ctx context.Context, v api.Session) error {
	v.Epoch--
	return c.Client.Set(ctx, c.Key(v), "DISABLED", 7*24*time.Hour).Err()
}
