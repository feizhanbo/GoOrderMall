package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"github.com/redis/go-redis/v9"
	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/seckill/api"
	"strconv"
	"strings"
	"time"
)

// Missing group state, a trimmed entry or a lost marker invalidates the epoch.
// A fresh stream may have no group before the first read.
func (c Cache) Healthy(ctx context.Context, v api.Session) (bool, error) {
	key := c.Key(v)
	n, e := c.Client.Eval(ctx, `
 if redis.call('TYPE',KEYS[1]).ok~='hash' or redis.call('HGET',KEYS[1],'state')~='READY' then return 0 end
 local last=redis.call('HGET',KEYS[1],'last_stream_id')
 if last then
 if redis.call('TYPE',KEYS[2]).ok~='stream' or #redis.call('XRANGE',KEYS[2],last,last)==0 then return 0 end
 local count=redis.call('HGET',KEYS[1],'entries')
 if count and tonumber(count)~=redis.call('XLEN',KEYS[2]) then return 0 end
 end
 return 1`, []string{key, key + ":requests"}).Int()
	return n == 1, e
}

type Baseline struct {
	Quotas []inv.Quota
	Counts map[string]uint64
	Marks  map[string]string
	Queue  []api.Request
}

func (c Cache) Restore(ctx context.Context, a api.Activity, v api.Session, b Baseline) error {
	if e := c.Stage(ctx, a, v, b.Quotas, false); e != nil {
		return e
	}
	key := c.Key(v)
	values := map[string]any{"state": "RESTORING", "entries": len(b.Queue)}
	for field, count := range b.Counts {
		values[field] = count
	}
	for no, value := range b.Marks {
		values["request:"+no] = value
	}
	if e := c.Client.HSet(ctx, key, values).Err(); e != nil {
		return e
	}
	for _, r := range b.Queue {
		r.Epoch = v.Epoch
		raw, e := AcceptedEvent(r)
		if e != nil {
			return e
		}
		id, e := c.Client.XAdd(ctx, &redis.XAddArgs{Stream: key + ":requests", Values: map[string]any{"event": raw}}).Result()
		if e != nil {
			return e
		}
		values["request:"+r.No] = id
		values["last_stream_id"] = id
	}
	if e := c.Client.HSet(ctx, key, values).Err(); e != nil {
		return e
	}
	fields, e := c.Client.HGetAll(ctx, key).Result()
	if e != nil {
		return e
	}
	for k, val := range values {
		if fields[k] != fmt.Sprint(val) {
			return api.ErrVersion
		}
	}
	for _, q := range b.Quotas {
		if fields[fmt.Sprintf("%d:available", q.SKU)] != strconv.FormatUint(q.Available, 10) {
			return api.ErrVersion
		}
	}
	n, e := c.Client.Eval(ctx, `if redis.call('HGET',KEYS[1],'state')~='RESTORING' or redis.call('XLEN',KEYS[2])~=tonumber(ARGV[1]) then return 0 end
 redis.call('HSET',KEYS[1],'state','READY');return 1`, []string{key, key + ":requests"}, len(b.Queue)).Int()
	if e != nil {
		return e
	}
	if n != 1 {
		return api.ErrState
	}
	return nil
}
func (c Cache) Pending(ctx context.Context, v api.Session) (uint64, error) {
	p, e := c.Client.XPending(ctx, c.Key(v)+":requests", OrderGroup).Result()
	if e != nil {
		if strings.HasPrefix(e.Error(), "NOGROUP") || errors.Is(e, redis.Nil) {
			return 0, nil
		}
		return 0, e
	}
	return uint64(p.Count), nil
}
func (c Cache) Retain(ctx context.Context, v api.Session, at time.Time) error {
	key := c.Key(v)
	_, e := c.Client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.ExpireAt(ctx, key, at.Add(7*24*time.Hour+time.Second))
		p.ExpireAt(ctx, key+":requests", at.Add(7*24*time.Hour+time.Second))
		return nil
	})
	return e
}

// Behind the cursor with no PEL entry means neither XREADGROUP nor XCLAIM can deliver.
func (c Cache) Lost(ctx context.Context, v api.Session, no string) (bool, error) {
	key := c.Key(v)
	n, e := c.Client.Eval(ctx, `
 local id=redis.call('HGET',KEYS[1],'request:'..ARGV[1])
 if not id or not id:match('^%d+%-%d+$') or #redis.call('XRANGE',KEYS[2],id,id)==0 then return 1 end
 for _,g in ipairs(redis.call('XINFO','GROUPS',KEYS[2])) do
   local name,last
   for i=1,#g,2 do
    if g[i]=='name' then name=g[i+1] end
    if g[i]=='last-delivered-id' then last=g[i+1] end
   end
   if name==ARGV[2] and last and #redis.call('XRANGE',KEYS[2],id,last,'COUNT',1)>0 and #redis.call('XPENDING',KEYS[2],name,id,id,1)==0 then return 1 end
 end
 return 0`, []string{key, key + ":requests"}, no, OrderGroup).Int()
	return n == 1, e
}
