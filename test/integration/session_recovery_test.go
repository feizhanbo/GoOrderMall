//go:build integration

package integration

import (
	"context"
	inv "ordersys/internal/modules/inventory/api"
	order "ordersys/internal/modules/order/application"
	odb "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/api"
	sk "ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"

	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"testing"
	"time"
)

type settledUnpaid struct{ pay.Closing }

func (settledUnpaid) Settle(context.Context, string) (pay.Settlement, error) {
	return pay.Settlement{Status: "CLOSED"}, nil
}

func TestSessionRecovery(t *testing.T) {
	for _, finish := range []bool{false, true} {
		name := "open"
		if finish {
			name = "ended"
		}
		t.Run(name, func(t *testing.T) {
			ctx, f, s, key, r := deliveryFixture(t)
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			exec := func(query string) { t.Helper(); _, e := f.db.ExecContext(ctx, query); must(e) }
			holdDelivery(t, ctx, s, r)
			stock := invService(t, f)
			_, e := adjust(stock, "initial", change(1, 5))
			must(e)
			k := inv.QuotaKey{SessionID: 7, SKU: 1, Warehouse: inv.DefaultWarehouse}
			_, e = stock.AllocateQuota(ctx, k, 3)
			must(e)
			rec := order.Recovery{Store: odb.Store{DB: f.db.DB, Timeout: 10 * time.Second}, Inventory: stock}
			s.Lease = 10 * time.Second
			s.Inventory = stock
			s.Orders = rec
			feedback := app.Feedback{Admission: s.Admission, Orders: rec}
			exec("INSERT INTO seckill_activity(id,activity_no,activity_name,start_at,end_at,status,published_at) VALUES(1,'sale','sale',UTC_TIMESTAMP()-INTERVAL 1 HOUR,UTC_TIMESTAMP()+INTERVAL 1 HOUR,'OPEN',UTC_TIMESTAMP())")
			exec("INSERT INTO seckill_session(id,session_no,activity_id,start_at,end_at,status,warmed_at,admission_enabled) SELECT 7,'S',id,start_at,end_at,'OPEN',UTC_TIMESTAMP(),1 FROM seckill_activity")
			exec("INSERT INTO seckill_session_sku(session_id,sku_id,seckill_price,planned_quota,per_user_limit) VALUES(7,1,999,3,2)")
			batch, e := s.Cache.ReadGroup(ctx, key, "lost", s.Lease)
			must(e)
			if len(batch) != 1 {
				t.Fatal("no pending delivery")
			}
			if finish {
				h := s.Cache.Key(sk.Session{ID: 7, Epoch: 1})
				must(f.r.HSet(ctx, h, "state", "READY", "request:"+r.No, batch[0].ID, "last_stream_id", batch[0].ID).Err())
				exec("UPDATE seckill_request SET accepted_at=UTC_TIMESTAMP(3)-INTERVAL 10 SECOND")
				must(s.Maintain(ctx, 7))
				requireCount(t, f.db, "seckill_session WHERE epoch=1", 1)
				must(s.Cache.Ack(ctx, batch[0]))
			} else {
				must(f.r.Del(ctx, s.Cache.StreamKey(key)).Err())
			}
			must(s.Maintain(ctx, 7))
			key.Epoch = 2
			hash := s.Cache.Key(sk.Session{ID: 7, Epoch: 2})
			assert := func(left, user string) {
				t.Helper()
				fields, e := f.r.HGetAll(ctx, hash).Result()
				must(e)
				if fields["1:available"] != left || fields["1:user:1"] != user {
					t.Fatal(fields)
				}
			}
			assert("2", "1")
			if e = s.Consume(ctx, batch[0]); e == nil {
				t.Fatal("stale delivery accepted")
			}
			requireCount(t, f.db, "order_main", 0)
			if finish {
				exec("UPDATE seckill_session SET end_at=UTC_TIMESTAMP(3) WHERE id=7")
				must(s.Maintain(ctx, 7))
				requireCount(t, f.db, "inventory_seckill_quota WHERE status='STOPPED' AND available_quota=3", 1)
			}
			must(s.Poll(ctx, key))
			requireCount(t, f.db, "order_main WHERE status='PENDING_PAYMENT'", 1)
			requireCount(t, f.db, "inventory_reservation", 1)
			if finish {
				must(s.Maintain(ctx, 7))
				must(s.Maintain(ctx, 7))
				requireCount(t, f.db, "inventory_seckill_quota WHERE status='DRAINED' AND available_quota=0 AND reserved_quota=1 AND released_quota=2", 1)
				if f.r.TTL(ctx, hash).Val() >= 0 {
					t.Fatal("expired before settlement")
				}
			} else {
				must(f.r.Del(ctx, hash, hash+":requests").Err())
				must(s.Maintain(ctx, 7))
				key.Epoch = 3
				hash = s.Cache.Key(sk.Session{ID: 7, Epoch: 3})
				assert("2", "1")
			}
			o, e := rec.QueryByRequest(ctx, r.No)
			must(e)
			_, _, e = rec.Cancel(ctx, r.User, o.No, "12345678-1234-4234-8234-000000000001", "test", "test")
			must(e)
			closer := order.Closing{Recovery: rec, Payments: settledUnpaid{}}
			must(closer.Finish(ctx, o.No, "test"))
			for _, kind := range []string{"InventoryReservationReleased", "OrderClosed"} {
				var id string
				must(f.db.GetContext(ctx, &id, "SELECT event_id FROM outbox_events WHERE event_type=?", kind))
				record, e := outbox.Read(ctx, f.db.DB, time.Second, id)
				must(e)
				must(feedback.ConsumeFact(ctx, record.Envelope))
				must(feedback.ConsumeFact(ctx, record.Envelope))
			}
			jobs := tasks.Store{DB: f.db.DB, Timeout: time.Second}
			var nos []string
			must(f.db.SelectContext(ctx, &nos, "SELECT task_no FROM worker_tasks WHERE task_type=?", app.MatchTask))
			if len(nos) != 2 {
				t.Fatal(nos)
			}
			for _, no := range nos {
				job, e := jobs.ReadByNo(ctx, no)
				must(e)
				must(feedback.Jobs()[0].Handler(ctx, job))
				must(feedback.Jobs()[0].Handler(ctx, job))
			}
			requireCount(t, f.db, "seckill_user_quota WHERE reserved_qty=0 AND purchased_qty=0", 1)
			requireCount(t, f.db, "worker_tasks WHERE task_type='seckill.return.v1'", 1)
			var no string
			must(f.db.GetContext(ctx, &no, "SELECT task_no FROM worker_tasks WHERE task_type=?", app.ReturnTask))
			ret, e := jobs.ReadByNo(ctx, no)
			must(e)
			restore := feedback.Jobs()[1].Handler
			requireCount(t, f.db, "seckill_request WHERE return_pending=1", 1)
			if finish {
				must(s.Maintain(ctx, 7))
				requireCount(t, f.db, "seckill_session WHERE settled_at IS NOT NULL", 0)
			}
			if !finish {
				must(f.r.HSet(ctx, hash, "1:available", "invalid").Err())
				if restore(ctx, ret) == nil {
					t.Fatal("redis failure lost")
				}
				must(f.r.HSet(ctx, hash, "1:available", "2").Err())
			}
			must(restore(ctx, ret))
			must(restore(ctx, ret))
			requireCount(t, f.db, "seckill_request WHERE return_pending=0", 1)
			if finish {
				must(s.Maintain(ctx, 7))
				ttl, e := f.r.TTL(ctx, hash).Result()
				must(e)
				if ttl < 7*24*time.Hour-time.Minute || ttl > 7*24*time.Hour+2*time.Second {
					t.Fatal(ttl)
				}
				requireCount(t, f.db, "inventory_stock WHERE available_stock=5 AND seckill_locked_stock=0", 1)
			} else {
				assert("3", "0")
				must(s.Rebuild(ctx, 7))
				hash = s.Cache.Key(sk.Session{ID: 7, Epoch: 4})
				must(restore(ctx, ret))
				if f.r.HGet(ctx, hash, "1:available").Val() != "3" {
					t.Fatal("double credit")
				}
			}
		})
	}
}
