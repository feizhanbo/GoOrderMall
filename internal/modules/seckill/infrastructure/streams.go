package infrastructure

import (
	"context"
	"errors"
	"github.com/redis/go-redis/v9"
	"ordersys/internal/modules/seckill/api"
	"strings"
	"time"
)

const OrderGroup = "seckill-order-v1"

type Stream struct{ Session, Epoch uint64 }

func (c Cache) StreamKey(s Stream) string {
	return c.Key(api.Session{ID: s.Session, Epoch: s.Epoch}) + ":requests"
}

// Scan original transport epochs, including sessions disabled after admission.
func (s Store) Streams(ctx context.Context, after Stream) (list []Stream, err error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT DISTINCT r.session_id,r.epoch FROM seckill_request r LEFT JOIN seckill_session s ON s.id=r.session_id
 WHERE (r.session_id>? OR (r.session_id=? AND r.epoch>?)) AND s.rebuild_until IS NULL AND s.settled_at IS NULL AND r.status NOT IN ('PREPARED','REJECTED') ORDER BY r.session_id,r.epoch LIMIT 32`, after.Session, after.Session, after.Epoch)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var v Stream
		if e = rows.Scan(&v.Session, &v.Epoch); e != nil {
			return nil, e
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

type Delivery struct {
	Stream
	ID, Body string
}

// Redis 5 has XPENDING/XCLAIM, but no XAUTOCLAIM. Never create an empty
// stream when a published epoch is missing.
func (c Cache) ReadGroup(ctx context.Context, s Stream, owner string, idle time.Duration) ([]Delivery, error) {
	key := c.StreamKey(s)
	exists, err := c.Client.Exists(ctx, key).Result()
	if err != nil || exists == 0 {
		return nil, err
	}
	if e := c.Client.XGroupCreate(ctx, key, OrderGroup, "0").Err(); e != nil && !strings.HasPrefix(e.Error(), "BUSYGROUP") {
		return nil, e
	}
	pending, e := c.Client.XPendingExt(ctx, &redis.XPendingExtArgs{Stream: key, Group: OrderGroup, Start: "-", End: "+", Count: 64}).Result()
	if e != nil {
		return nil, e
	}
	var ids []string
	for _, p := range pending {
		if p.Idle >= idle {
			ids = append(ids, p.ID)
			if len(ids) == 8 {
				break
			}
		}
	}
	var messages []redis.XMessage
	if len(ids) > 0 {
		messages, e = c.Client.XClaim(ctx, &redis.XClaimArgs{Stream: key, Group: OrderGroup, Consumer: owner, MinIdle: idle, Messages: ids}).Result()
		if e != nil {
			return nil, e
		}
	}
	fresh, e := c.Client.XReadGroup(ctx, &redis.XReadGroupArgs{Group: OrderGroup, Consumer: owner, Streams: []string{key, ">"}, Count: 24, Block: -1}).Result()
	if e != nil && !errors.Is(e, redis.Nil) {
		return nil, e
	}
	for _, part := range fresh {
		messages = append(messages, part.Messages...)
	}
	var out []Delivery
	for _, m := range messages {
		body, _ := m.Values["event"].(string)
		if len(m.Values) != 1 {
			body = ""
		}
		out = append(out, Delivery{s, m.ID, body})
	}
	return out, nil
}
func (c Cache) Ack(ctx context.Context, d Delivery) error {
	return c.Client.XAck(ctx, c.StreamKey(d.Stream), OrderGroup, d.ID).Err()
}

// Reconstruct only the original marked delivery, never debit or requeue a forged copy.
func (c Cache) Repair(ctx context.Context, r api.Request, d Delivery) error {
	raw, e := AcceptedEvent(r)
	if e != nil {
		return e
	}
	key := c.Key(api.Session{ID: r.Session, Epoch: r.Epoch})
	return c.Client.Eval(ctx, `
 if redis.call('HGET',KEYS[1],ARGV[1])~=ARGV[2] then return 0 end
 local id=redis.call('XADD',KEYS[2],'*','event',ARGV[3])
 redis.call('HSET',KEYS[1],ARGV[1],id,'last_stream_id',id,'entries',redis.call('XLEN',KEYS[2]))
 return 1`, []string{key, c.StreamKey(d.Stream)}, "request:"+r.No, d.ID, raw).Err()
}
