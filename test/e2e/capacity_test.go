//go:build integration

package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"ordersys/internal/modules/user/infrastructure"
	"sort"
	"strings"
	"testing"
	"time"
)

type saleLoad struct {
	*suite
	path, sku string
	clients   []*http.Client
	users     []buyer
}

func newSaleLoad(t *testing.T, n int, faults *saleFaults) *saleLoad {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	t.Cleanup(cancel)
	s := &suite{load: true, faults: faults, T: t, ctx: ctx, consume: true, admission: true, seckill: true, client: &http.Client{Timeout: 15 * time.Second}}
	t.Cleanup(s.client.CloseIdleConnections)
	s.setup()
	h := &saleLoad{suite: s}
	for i := 2; i <= 33; i++ {
		d := net.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, byte(i))}}
		c := &http.Client{Transport: &http.Transport{DialContext: d.DialContext, MaxIdleConnsPerHost: 8}, Timeout: 15 * time.Second}
		t.Cleanup(c.CloseIdleConnections)
		h.clients = append(h.clients, c)
	}
	codec, e := infrastructure.NewTokens([]byte(s.cfg.Auth.SigningKey))
	check(t, e)
	// Only seed identities in the isolated database. All purchases go through HTTP.
	var rows []string
	now := time.Now().UTC()
	for i := 1; i <= n; i++ {
		id := uint64(i)
		token, e := codec.Sign(id, id, now, now.Add(14*time.Minute), s.key())
		check(t, e)
		h.users = append(h.users, buyer{token, fmt.Sprint(i)})
		rows = append(rows, fmt.Sprintf("(%d,'load_%d','load_%d','disabled')", i, i, i))
		if i%500 == 0 || i == n {
			_, e = s.db.ExecContext(ctx, "INSERT INTO user_user(id,user_no,username,password_hash) VALUES "+strings.Join(rows, ","))
			check(t, e)
			rows = nil
		}
	}
	for _, q := range []string{
		"INSERT INTO user_session(id,user_id,created_at,expires_at,updated_at) SELECT id,id,UTC_TIMESTAMP(),UTC_TIMESTAMP()+INTERVAL 1 HOUR,UTC_TIMESTAMP() FROM user_user",
		"INSERT INTO user_address(id,user_id,receiver_name,receiver_mobile,province,city,district,detail_address,is_default) SELECT id,id,'buyer','13800000000','P','C','D','street',1 FROM user_user",
	} {
		_, e = s.db.ExecContext(ctx, q)
		check(t, e)
	}
	h.cfg.Tasks.Poll = time.Second
	h.cfg.Tasks.Concurrency = 1
	h.cfg.RabbitMQ.Poll = 500 * time.Millisecond
	h.cfg.RabbitMQ.Batch = 96
	return h
}
func (h *saleLoad) publish(n int) {
	a, route, _, _, _ := h.sale(n, n, 1)
	h.sku = a
	h.path = route + "/requests"
}
func (h *saleLoad) buy(i int, key string) result {
	u := h.users[i]
	return h.send(h.clients[i%len(h.clients)], u.token, "POST", h.path, key, obj{"address_id": u.address, "session_version": "1", "sku_id": h.sku, "quantity": 1})
}

func TestSeckillCapacity(t *testing.T) {
	const total = 6150
	h := newSaleLoad(t, total, nil)
	var flush, syncBin, buffer int64
	check(t, h.db.QueryRowContext(h.ctx, "SELECT @@innodb_flush_log_at_trx_commit,@@sync_binlog,@@innodb_buffer_pool_size").Scan(&flush, &syncBin, &buffer))
	t.Logf("InnoDB flush=%d sync_binlog=%d buffer_pool=%d", flush, syncBin, buffer)
	h.workers(true)
	h.publish(total)
	confirmed := map[string]bool{}
	base := 0
	for _, step := range [][2]int{{25, 2}, {50, 2}, {100, 60}} {
		rate, n := step[0], step[0]*step[1]
		type sample struct {
			r       result
			elapsed time.Duration
		}
		ch := make(chan sample, n)
		start := time.Now()
		var last time.Duration
		for i := 0; i < n; i++ {
			time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second / time.Duration(rate))))
			last = time.Since(start)
			go func(id int, key string) { at := time.Now(); r := h.buy(id, key); ch <- sample{r, time.Since(at)} }(base+i, h.key())
		}
		stop := start.Add(time.Duration(step[1]) * time.Second)
		var times []time.Duration
		distribution := map[string]int{}
		nos := map[string]bool{}
		for i := 0; i < n; i++ {
			v := <-ch
			times = append(times, v.elapsed)
			label := fmt.Sprint(v.r.status, "/", v.r.Code)
			if v.r.err != nil {
				label = "transport"
				if e, ok := v.r.err.(net.Error); ok && e.Timeout() {
					label = "timeout"
				}
			}
			distribution[label]++
			if v.r.status == 202 && v.r.err == nil && v.r.Data["status"] == "ACCEPTED" {
				no := h.field(v.r.Data, "request_no")
				nos[no] = true
				confirmed[no] = true
			}
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		p95 := times[(n*95+99)/100-1]
		base += n
		t.Logf("rate=%d n=%d last=%v HTTP=%v accepted=%d p95=%v max=%v orders=%d", rate, n, last, distribution, len(nos), p95, times[n-1], h.count("order_main"))
		if rate == 100 && (len(nos) != n || p95 > 500*time.Millisecond || last > time.Duration(step[1])*time.Second+100*time.Millisecond) {
			t.Error("admission target missed")
		}
		if rate == 100 {
			for time.Since(stop) < 60*time.Second && (h.count("seckill_request WHERE status='ORDER_CREATED'") < base || h.count("outbox_events WHERE event_type='SeckillOrderCreated' AND status='PUBLISHED'") < base) {
				time.Sleep(500 * time.Millisecond)
			}
			t.Logf("drain=%v created=%d accepted=%d processing=%d outbox=%d", time.Since(stop), h.count("seckill_request WHERE status='ORDER_CREATED'"), h.count("seckill_request WHERE status='ACCEPTED'"), h.count("seckill_request WHERE status='PROCESSING'"), h.count("outbox_events WHERE status='PUBLISHED'"))
			if time.Since(stop) > 60*time.Second {
				t.Error("drain target missed")
			}
			h.snapshot(confirmed)
			if t.Failed() {
				// Record convergence separately. Never extend the 60 s pass threshold.
				deadline := time.Now().Add(90 * time.Second)
				for time.Now().Before(deadline) && h.count("seckill_request WHERE status IN ('PREPARED','ACCEPTED','PROCESSING')") > 0 {
					time.Sleep(time.Second)
				}
				h.snapshot(confirmed)
			}
			h.audit(total)
		}
	}
}
func (h *saleLoad) audit(n int) {
	for _, q := range []string{"order_main WHERE status='PENDING_PAYMENT'", "seckill_request WHERE status='ORDER_CREATED'", "order_seckill_link", "inventory_reservation WHERE status='RESERVED'", "seckill_request r JOIN order_seckill_link l ON l.request_no=r.request_no AND l.order_no=r.order_no JOIN order_main m ON m.order_no=l.order_no AND m.user_id=r.user_id WHERE l.reservation_no IS NOT NULL AND m.payable_amount=999", "seckill_user_quota WHERE reserved_qty=1 AND purchased_qty=0", "outbox_events WHERE event_type='SeckillOrderCreated'"} {
		if got := h.count(q); got != n {
			h.Errorf("%s: %d want %d", q, got, n)
		}
	}
	if h.count("seckill_request r JOIN outbox_events e ON e.aggregate_id=r.request_no WHERE e.event_type='SeckillOrderCreated' AND e.status='PUBLISHED'") != n {
		h.Error("order messages not fully published")
	}
	if h.count("inventory_seckill_quota WHERE available_quota=0 AND reserved_quota=?", n) != 1 {
		h.Error("quota mismatch")
	}
}

func (h *saleLoad) snapshot(confirmed map[string]bool) {
	rows, e := h.db.QueryContext(h.ctx, "SELECT request_no,status FROM seckill_request")
	check(h.T, e)
	defer rows.Close()
	matched := 0
	all, seen := map[string]int{}, map[string]int{}
	for rows.Next() {
		var no, status string
		check(h.T, rows.Scan(&no, &status))
		all[status]++
		if confirmed[no] {
			seen[status]++
			matched++
		}
	}
	check(h.T, rows.Err())
	h.Logf("orders=%d reservations=%d held=%d manual/failed=%d", h.count("order_main"), h.count("inventory_reservation"), h.count("seckill_limit_operation WHERE status='HELD'"), h.count("seckill_request WHERE status IN ('FAILED','COMPENSATED')"))
	h.Logf("DB=%v HTTP202=%v missing=%d", all, seen, len(confirmed)-matched)
	if len(confirmed) != matched {
		h.Error("missing durable acceptance")
	}
}
