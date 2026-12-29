//go:build integration

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/redis/go-redis/v9"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/api"
	orderapp "ordersys/internal/modules/order/application"
	orderdb "ordersys/internal/modules/order/infrastructure"
	sk "ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	store "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"os"
	"testing"
	"time"
)

type unavailableOrder struct{ calls int }

func (u *unavailableOrder) QueryByRequest(context.Context, string) (order.SeckillOrder, error) {
	u.calls++
	return order.SeckillOrder{}, context.DeadlineExceeded
}
func (u *unavailableOrder) CreateSeckillOrder(context.Context, order.CreateOrderCommand, string) (order.SeckillOrder, error) {
	panic("cannot create on unknown lookup")
}
func deliveryFixture(t *testing.T) (context.Context, *riskFixture, app.Consumer, store.Stream, sk.Request) {
	t.Helper()
	f := newRisk(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	svc := app.Consumer{Admission: app.Admission{Campaigns: app.Campaigns{Store: store.Store{DB: f.db.DB}, Cache: store.Cache{Client: f.r, Prefix: f.prefix}, Timeout: 10 * time.Second}}, Owner: "first", Lease: 100 * time.Millisecond}
	key := store.Stream{Session: 7, Epoch: 1}
	r := sk.Request{Submit: sk.Submit{SKU: 1, Address: 2, Version: 1, Quantity: 1}, Session: 7, User: 1, Epoch: 1, Price: 999, Key: "12345678-1234-4234-8234-000000000001", No: "SKR-accepted", Trace: "consumer-test", Event: "12345678-1234-4234-8234-000000000002", Digest: make([]byte, 32), Created: time.Now().UTC().Truncate(time.Millisecond)}
	address := []byte(`{"address_id":"2","recipient_name":"buyer","phone":"000123","province":"p","city":"c","district":"d","detail":"street","postal_code":null}`)
	sku := []byte(`{"product_id":"1","sku_id":"1","product_name":"tea","sku_name":"green","attributes":{"color":"green"}}`)
	var a, b map[string]any
	must(json.Unmarshal(address, &a))
	must(json.Unmarshal(sku, &b))
	raw, e := json.Marshal([]any{"1", "7", "1", "1", 1, a, b, 999, "CNY"})
	must(e)
	hash := sha256.Sum256(raw)
	r.Snapshot = hash[:]
	must(svc.Store.Within(ctx, false, func(tx store.Tx) error {
		if err := tx.Prepare(r, address, sku, r.Created); err != nil {
			return err
		}
		return tx.Decide(r, "", r.Created)
	}))
	data, e := store.AcceptedEvent(r)
	must(e)
	_, e = f.r.XAdd(ctx, &redis.XAddArgs{Stream: svc.Cache.StreamKey(key), Values: map[string]any{"event": data}}).Result()
	must(e)
	return ctx, f, svc, key, r
}
func holdDelivery(t *testing.T, ctx context.Context, s app.Consumer, r sk.Request) {
	t.Helper()
	err := s.Store.Within(ctx, false, func(tx store.Tx) error {
		_, e := tx.Hold(sk.Hold{RequestNo: r.No, LimitKey: sk.LimitKey{UserID: r.User, SessionID: r.Session, SKU: r.SKU}, Quantity: 1, Limit: 2})
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestSeckillDelivery(t *testing.T) {
	ctx, f, s, key, r := deliveryFixture(t)
	orders := &unavailableOrder{}
	s.Orders = orders
	if e := s.Poll(ctx, key); !errors.Is(e, sk.ErrMissing) || orders.calls != 0 {
		t.Fatal("missing HELD", e)
	}
	requireCount(t, f.db, "seckill_request WHERE status='ACCEPTED'", 1)
	holdDelivery(t, ctx, s, r)
	s.Owner = "next"
	time.Sleep(150 * time.Millisecond)
	if e := s.Poll(ctx, key); !errors.Is(e, context.DeadlineExceeded) || orders.calls != 1 {
		t.Fatal("unverified replay", e)
	}
	requireCount(t, f.db, "seckill_request WHERE status='PROCESSING'", 1)
	pending, e := f.r.XPending(ctx, s.Cache.StreamKey(key), store.OrderGroup).Result()
	if e != nil || pending.Count != 1 || pending.Consumers["next"] != 1 {
		t.Fatal(pending, e)
	}
	_, e = f.r.XAdd(ctx, &redis.XAddArgs{Stream: s.Cache.StreamKey(key), Values: map[string]any{"event": "invalid"}}).Result()
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Poll(ctx, key); e != nil && !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	requireCount(t, f.db, "seckill_stream_quarantine", 1)
	requireCount(t, f.db, "order_main", 0)
}

type lostQuotaReply struct {
	inv.Service
	inv.QuotaService
	calls int
}

func (s *lostQuotaReply) ReserveQuota(ctx context.Context, x inv.QuotaRequest) (inv.QuotaReservation, error) {
	s.calls++
	_, e := s.QuotaService.ReserveQuota(ctx, x)
	if e != nil {
		return inv.QuotaReservation{}, e
	}
	return inv.QuotaReservation{}, context.DeadlineExceeded
}

func TestSeckillOrderReplay(t *testing.T) {
	ctx, f, s, key, r := deliveryFixture(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	holdDelivery(t, ctx, s, r)
	stock := invService(t, f)
	_, e := adjust(stock, "initial", change(1, 5))
	must(e)
	k := inv.QuotaKey{SessionID: r.Session, SKU: r.SKU, Warehouse: inv.DefaultWarehouse}
	_, e = stock.AllocateQuota(ctx, k, 3)
	must(e)
	lost := &lostQuotaReply{Service: stock, QuotaService: stock}
	rec := orderapp.Recovery{Store: orderdb.Store{DB: f.db.DB, Timeout: 10 * time.Second}, Inventory: lost}
	s.Orders = rec
	var addr, sku []byte
	must(f.db.QueryRowContext(ctx, "SELECT address_snapshot,sku_snapshot FROM seckill_request WHERE request_no=?", r.No).Scan(&addr, &sku))
	cmd := order.CreateOrderCommand{Request: r.No, Session: r.Session, SKU: r.SKU, Version: r.Version, User: r.User, Quantity: 1, Price: r.Price, Currency: "CNY", Accepted: contract.Timestamp{Time: r.Created}}
	must(json.Unmarshal(addr, &cmd.Address))
	must(json.Unmarshal(sku, &cmd.Item))
	no, e := rec.AnchorSeckill(ctx, cmd, r.Trace)
	must(e)
	if _, e = rec.AnchorSeckill(ctx, cmd, r.Trace); e == nil {
		t.Fatal("duplicate anchor")
	}
	conflict := cmd
	conflict.Price++
	if _, e = rec.ResumeSeckillOrder(ctx, conflict, r.Trace); !errors.Is(e, order.ErrRequestConflict) {
		t.Fatal(e)
	}
	batch, e := s.Cache.ReadGroup(ctx, key, s.Owner, s.Lease)
	must(e)
	if len(batch) != 1 {
		t.Fatal(len(batch))
	}
	// Failure after Order committed but before Seckill associated the order.
	_, e = f.db.ExecContext(ctx, "CREATE TRIGGER stop_link BEFORE INSERT ON outbox_events FOR EACH ROW BEGIN IF NEW.aggregate_type='SeckillRequest' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rollback'; END IF; END")
	must(e)
	if s.Consume(ctx, batch[0]) == nil {
		t.Fatal("outbox failure ignored")
	}
	requireCount(t, f.db, "seckill_request WHERE status='PROCESSING' AND order_no IS NULL", 1)
	requireCount(t, f.db, "order_main WHERE status='PENDING_PAYMENT' AND order_type='SECKILL' AND payable_amount=999 AND payment_deadline BETWEEN created_at+INTERVAL 10 MINUTE AND created_at+INTERVAL 11 MINUTE", 1)
	_, e = f.db.ExecContext(ctx, "DROP TRIGGER stop_link")
	must(e)
	time.Sleep(150 * time.Millisecond)
	must(s.Consume(ctx, batch[0]))
	// Simulate exit after commit before XACK, then a duplicate message.
	time.Sleep(150 * time.Millisecond)
	s.Owner = "replacement"
	_, e = f.r.XAdd(ctx, &redis.XAddArgs{Stream: s.Cache.StreamKey(key), Values: map[string]any{"event": batch[0].Body}}).Result()
	must(e)
	must(s.Poll(ctx, key))
	pending, e := f.r.XPending(ctx, s.Cache.StreamKey(key), store.OrderGroup).Result()
	must(e)
	if pending.Count != 0 || lost.calls != 1 {
		t.Fatal(pending.Count, lost.calls)
	}
	requireCount(t, f.db, "order_main", 1)
	requireCount(t, f.db, "order_seckill_link WHERE reservation_no IS NOT NULL", 1)
	requireCount(t, f.db, "inventory_reservation WHERE biz_type='SECKILL'", 1)
	requireCount(t, f.db, "outbox_events WHERE aggregate_type='SeckillRequest'", 1)
	q, e := stock.QueryQuota(ctx, k)
	must(e)
	if q.Reserved != 1 || q.Available != 2 {
		t.Fatal(q)
	}
	result, e := s.Query(ctx, r.User, r.No)
	must(e)
	if result.Status != "ORDER_CREATED" || result.Order == nil || *result.Order != no {
		t.Fatal(result)
	}
	if file := os.Getenv("ORDERSYS_SECKILL_ORDER_FIXTURES"); file != "" {
		var id string
		must(f.db.GetContext(ctx, &id, "SELECT event_id FROM outbox_events WHERE aggregate_type='SeckillRequest'"))
		record, e := outbox.Read(ctx, f.db.DB, time.Second, id)
		must(e)
		raw, e := json.Marshal(map[string]any{"command": cmd, "event": record.Envelope, "result": result})
		must(e)
		must(os.WriteFile(file, raw, 0600))
	}
}

func TestSeckillConcurrentCreate(t *testing.T) {
	ctx, f, s, _, r := deliveryFixture(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	holdDelivery(t, ctx, s, r)
	stock := invService(t, f)
	_, e := adjust(stock, "initial", change(1, 5))
	must(e)
	k := inv.QuotaKey{SessionID: r.Session, SKU: r.SKU, Warehouse: inv.DefaultWarehouse}
	_, e = stock.AllocateQuota(ctx, k, 3)
	must(e)
	rec := orderapp.Recovery{Store: orderdb.Store{DB: f.db.DB, Timeout: 10 * time.Second}, Inventory: stock}
	s.Orders = rec
	var addr, sku []byte
	must(f.db.QueryRowContext(ctx, "SELECT address_snapshot,sku_snapshot FROM seckill_request WHERE request_no=?", r.No).Scan(&addr, &sku))
	cmd := order.CreateOrderCommand{Request: r.No, Session: r.Session, SKU: r.SKU, Version: r.Version, User: r.User, Quantity: 1, Price: r.Price, Currency: "CNY", Accepted: contract.Timestamp{Time: r.Created}}
	must(json.Unmarshal(addr, &cmd.Address))
	must(json.Unmarshal(sku, &cmd.Item))

	type outcome struct {
		o order.SeckillOrder
		e error
	}
	results := make(chan outcome, 8)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func() { <-start; o, e := rec.CreateSeckillOrder(ctx, cmd, r.Trace); results <- outcome{o, e} }()
	}
	close(start)
	var no string
	for i := 0; i < cap(results); i++ {
		v := <-results
		must(v.e)
		if v.o.No == "" || no != "" && v.o.No != no || v.o.Status != "PENDING_PAYMENT" {
			t.Fatal("inconsistent creation", v.o)
		}
		no = v.o.No
	}
	requireCount(t, f.db, "order_main", 1)
	requireCount(t, f.db, "order_seckill_link", 1)
	requireCount(t, f.db, "inventory_reservation", 1)
	requireCount(t, f.db, "order_item WHERE spu_no IS NULL AND sku_no IS NULL AND spu_id=1 AND sku_id=1", 1)
	requireCount(t, f.db, "outbox_events WHERE aggregate_type='Order'", 1)
	q, e := stock.QueryQuota(ctx, k)
	must(e)
	if q.Reserved != 1 || q.Available != 2 {
		t.Fatal(q)
	}
}
