//go:build integration

package e2e

import (
	"net/url"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/redis"
	"ordersys/test/support"
	"testing"
	"time"
)

type saleFaults struct {
	mysql, mq *support.Proxy
	stop      func()
	restart   func(bool)
}

func (f *saleFaults) connect(s *suite) {
	u, e := url.Parse(s.cfg.RabbitMQ.URL)
	check(s.T, e)
	f.mq, e = support.NewProxy(u.Host)
	check(s.T, e)
	s.Cleanup(f.mq.Close)
	u.Host = f.mq.Addr()
	s.cfg.RabbitMQ.URL = u.String()
	f.mysql, e = support.NewProxy(s.cfg.MySQL.Addr)
	check(s.T, e)
	s.Cleanup(f.mysql.Close)
	s.cfg.MySQL.Addr = f.mysql.Addr()
}
func TestSeckillFaults(t *testing.T) {
	f := &saleFaults{}
	h := newSaleLoad(t, 24, f)
	stop := h.workers(true)
	h.publish(5)
	cache, e := redis.Open(h.ctx, h.cfg.Redis)
	check(t, e)
	defer cache.Close()
	stream := "ordersys:seckill:{1}:1:requests"
	pending := func() bool {
		p, e := cache.XPending(h.ctx, stream, db.OrderGroup).Result()
		return e == nil && p.Count == 1
	}
	created := func(n int) {
		h.wait("orders", func() bool { return h.count("seckill_request WHERE status='ORDER_CREATED'") == n })
	}
	key := h.key()
	first := h.field(h.expect(h.buy(0, key), 202), "request_no")
	created(1)
	h.wait("blocked ACK", pending)
	stop()
	check(t, cache.Save(h.ctx).Err())
	f.stop()
	f.restart(false)
	start := time.Now()
	h.wait("persisted pending", pending)
	stop = h.workers(true)
	h.wait("reclaimed", func() bool {
		p, e := cache.XPending(h.ctx, stream, db.OrderGroup).Result()
		return e == nil && p.Count == 0
	})
	if h.count("order_main") != 1 {
		t.Fatal("duplicate after commit")
	}
	t.Log("RDB pending reclaimed", time.Since(start))
	path := api + "seckill/requests/" + first
	h.expect(h.call(h.users[1].token, "GET", path, "", nil), 404)
	h.expect(h.call("", "GET", path, "", nil), 401)
	ch := make(chan result, 24)
	for i := 0; i < 8; i++ {
		go func() { ch <- h.buy(0, key) }()
	}
	for i := 0; i < 8; i++ {
		if h.expect(<-ch, 200)["request_no"] != first {
			t.Fatal("duplicate request")
		}
	}
	recoverBuy := func(i int) result {
		key := h.key()
		var r result
		h.wait("fresh admission after dependency restart", func() bool {
			r = h.buy(i, key)
			return r.status != 503
		})
		return r
	}
	r := recoverBuy(0)
	if r.status != 409 || r.Code != "SECKILL_LIMIT_EXCEEDED" {
		t.Fatalf("limit %d %s", r.status, r.Code)
	}
	stop()
	second := h.field(h.expect(recoverBuy(1), 202), "request_no")
	if h.count("order_main") != 1 {
		t.Fatal("consumer still running")
	}
	f.stop()
	if r = h.buy(2, h.key()); r.status != 503 {
		t.Fatalf("Redis outage %d %s", r.status, r.Code)
	}
	f.restart(true)
	start = time.Now()
	stop = h.workers(true)
	created(2)
	h.wait("rebuilt", func() bool { return h.count("seckill_session WHERE epoch>1 AND admission_enabled=1") == 1 })
	if h.get(h.users[1], api+"seckill/requests/"+second, 200)["status"] != "ORDER_CREATED" {
		t.Fatal("lost request")
	}
	h.expect(recoverBuy(2), 202)
	created(3)
	t.Log("Redis loss and new order", time.Since(start))
	f.mysql.Block(true)
	r = h.buy(3, h.key())
	f.mysql.Block(false)
	if r.status != 503 {
		t.Fatalf("DB outage %d %s", r.status, r.Code)
	}
	start = time.Now()
	h.expect(recoverBuy(3), 202)
	created(4)
	t.Log("DB restored", time.Since(start))
	h.wait("published", func() bool {
		return h.count("outbox_events WHERE event_type='SeckillOrderCreated' AND status='PUBLISHED'") == 4
	})
	f.mq.Block(true)
	for i := 4; i < 24; i++ {
		go func(i int) { ch <- h.buy(i, h.key()) }(i)
	}
	won := 0
	for i := 4; i < 24; i++ {
		v := <-ch
		if v.status == 202 {
			won++
		} else if v.status != 409 || v.Code != "SECKILL_SOLD_OUT" {
			t.Fatalf("last %d %s", v.status, v.Code)
		}
	}
	if won != 1 {
		t.Fatalf("last sold %d", won)
	}
	created(5)
	h.wait("relay failure", func() bool {
		return h.count("outbox_events WHERE event_type='SeckillOrderCreated' AND status<>'PUBLISHED' AND retry_count>0") == 1
	})
	f.mq.Block(false)
	start = time.Now()
	h.wait("republished", func() bool {
		return h.count("outbox_events WHERE event_type='SeckillOrderCreated' AND status='PUBLISHED'") == 5
	})
	t.Log("MQ restored", time.Since(start))
	h.audit(5)
	stop()
}
