//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"math"
	inv "ordersys/internal/modules/inventory/api"
	stock "ordersys/internal/modules/inventory/application"
	invdb "ordersys/internal/modules/inventory/infrastructure"
	order "ordersys/internal/modules/order/api"
	sk "ordersys/internal/modules/seckill/api"
	limit "ordersys/internal/modules/seckill/application"
	"testing"
	"time"
)

func TestQuota(t *testing.T) {
	db := recordsDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string) { t.Helper(); _, e := db.ExecContext(ctx, sql); must(e) }
	count := func(q string, n int) { t.Helper(); requireCount(t, db, q, n) }
	svc, e := stock.New(ctx, db.DB, 10*time.Second)
	must(e)
	limits, e := limit.New(db.DB, 10*time.Second)
	must(e)
	_, e = adjust(svc, "seed", change(1, 10), change(2, math.MaxInt64))
	must(e)
	k := inv.QuotaKey{SessionID: 77, SKU: 1, Warehouse: "DEFAULT"}
	q := func() inv.Quota {
		t.Helper()
		v, e := svc.QueryQuota(ctx, k)
		must(e)
		if v.Available+v.Reserved+v.Sold+v.Released != v.Total {
			t.Fatal(v)
		}
		return v
	}
	request := func(i int) inv.QuotaRequest {
		return inv.QuotaRequest{QuotaKey: k, RequestNo: fmt.Sprintf("req%d", i), OrderNo: fmt.Sprintf("order%d", i), UserID: 1, Quantity: 1}
	}
	decision := func(v inv.QuotaReservation) inv.QuotaDecision {
		return inv.QuotaDecision{RequestNo: v.RequestNo, OrderNo: v.OrderNo, ReservationNo: v.No}
	}
	only := func(errs []error, n int, other error) {
		t.Helper()
		for _, e := range errs {
			if e == nil {
				n--
			} else if !errors.Is(e, other) {
				t.Fatal(e)
			}
		}
		if n != 0 {
			t.Fatalf("success count difference %d", n)
		}
	}
	exec("CREATE TRIGGER reject_lock BEFORE INSERT ON inventory_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	if _, e = svc.AllocateQuota(ctx, k, 1); e == nil {
		t.Fatal("missing stock failure")
	}
	exec("DROP TRIGGER reject_lock")
	count("inventory_seckill_quota", 0)
	count("inventory_seckill_ledger", 0)
	invStock(t, svc, 1, 10, 10, 0, 0)
	only(parallelInv(12, func(i int) error { _, e := svc.AllocateQuota(ctx, k, 1); return e }), 12, nil)
	count("inventory_seckill_ledger", 1)
	if _, e = svc.AllocateQuota(ctx, k, 2); !errors.Is(e, inv.ErrConflict) {
		t.Fatal(e)
	}
	if v := q(); v.Available != 1 || v.Version != 1 {
		t.Fatal(v)
	}
	// An ordinary stock writer must not stall reservations on an already
	// allocated quota. The quota row still serializes the last unit.
	stockWriter, e := db.BeginTx(ctx, nil)
	must(e)
	defer stockWriter.Rollback()
	var locked uint64
	must(stockWriter.QueryRowContext(ctx, "SELECT sku_id FROM inventory_stock WHERE sku_id=1 FOR UPDATE").Scan(&locked))
	only(parallelInv(12, func(i int) error { _, e := svc.ReserveQuota(ctx, request(i)); return e }), 1, inv.ErrInsufficient)
	must(stockWriter.Rollback())
	count("inventory_reservation WHERE status='REJECTED'", 11)
	var winner, loser string
	must(db.GetContext(ctx, &winner, "SELECT seckill_request_no FROM inventory_reservation WHERE status='RESERVED'"))
	must(db.GetContext(ctx, &loser, "SELECT seckill_request_no FROM inventory_reservation WHERE status='REJECTED' LIMIT 1"))
	first, e := svc.QueryReservation(ctx, winner)
	must(e)
	rejected, e := svc.QueryReservation(ctx, loser)
	must(e)
	bad := first.QuotaRequest
	bad.Quantity++
	if _, e = svc.ReserveQuota(ctx, bad); !errors.Is(e, inv.ErrConflict) {
		t.Fatal(e)
	}
	if _, e = svc.GetReservation(ctx, inv.Normal, first.OrderNo); !errors.Is(e, inv.ErrMissing) {
		t.Fatal(e)
	}
	exec("CREATE TRIGGER reject_outbox BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	if _, e = svc.ReleaseQuota(ctx, decision(first)); e == nil {
		t.Fatal("missing outbox failure")
	}
	exec("DROP TRIGGER reject_outbox")
	if v := q(); v.Reserved != 1 || v.Version != 2 {
		t.Fatal(v)
	}
	r, e := svc.ReleaseQuota(ctx, decision(first))
	must(e)
	r2, e := svc.ReleaseQuota(ctx, decision(first))
	must(e)
	if r != r2 || r.ReturnTo != "QUOTA" {
		t.Fatal(r, r2)
	}
	if _, e = svc.ReserveQuota(ctx, rejected.QuotaRequest); !errors.Is(e, inv.ErrInsufficient) {
		t.Fatal(e)
	}
	count("outbox_events WHERE event_type='InventoryReservationReleased'", 1)
	only(parallelInv(8, func(i int) error { _, e := svc.ReserveQuota(ctx, request(20)); return e }), 8, nil)
	racer, e := svc.ReserveQuota(ctx, request(20))
	must(e)
	results := parallelInv(12, func(i int) error {
		var e error
		if i%2 == 0 {
			_, e = svc.ReleaseQuota(ctx, decision(racer))
		} else {
			_, e = svc.ConfirmQuota(ctx, decision(racer))
		}
		return e
	})
	only(results, 6, inv.ErrTerminal)
	if v := q(); v.Reserved != 0 || v.Sold+v.Available != 1 || v.Version != 5 {
		t.Fatal(v)
	}
	count("inventory_seckill_ledger", 5)
	// A separate session shares the same ordinary stock.
	k.SessionID++
	if _, e = svc.AllocateQuota(ctx, k, 10); !errors.Is(e, inv.ErrInsufficient) {
		t.Fatal(e)
	}
	_, e = svc.AllocateQuota(ctx, k, 5)
	must(e)
	key := sk.LimitKey{SessionID: k.SessionID, SKU: k.SKU, UserID: 1}
	h := sk.Hold{LimitKey: key, RequestNo: "req30", Quantity: 1, Limit: 2}
	only(parallelInv(12, func(i int) error { _, e := limits.HoldLimit(ctx, h); return e }), 12, nil)
	changed := h
	changed.Limit = 3
	if _, e = limits.HoldLimit(ctx, changed); !errors.Is(e, sk.ErrConflict) {
		t.Fatal(e)
	}
	only(parallelInv(12, func(i int) error {
		x := h
		x.RequestNo = fmt.Sprintf("extra%d", i)
		_, e := limits.HoldLimit(ctx, x)
		return e
	}), 1, sk.ErrExceeded)
	count("seckill_limit_operation", 2)
	exec("CREATE TRIGGER reject_quota BEFORE INSERT ON inventory_seckill_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	if _, e = svc.ReserveQuota(ctx, request(30)); e == nil {
		t.Fatal("missing quota failure")
	}
	exec("DROP TRIGGER reject_quota")
	if _, e = svc.QueryReservation(ctx, h.RequestNo); !errors.Is(e, inv.ErrMissing) {
		t.Fatal(e)
	}
	held, e := limits.QueryLimit(ctx, h.RequestNo)
	must(e)
	if held.Status != sk.Held || held.Hold != h {
		t.Fatal(held)
	}
	paid, e := svc.ReserveQuota(ctx, request(30))
	must(e)
	evt := envelope()
	evt.EventType = "OrderPaid"
	evt.Producer = "order"
	evt.AggregateType = "Order"
	evt.AggregateID = "order30"
	evt.Payload, e = json.Marshal(order.Paid{Order: paid.OrderNo, Payment: "payment", Reservation: paid.No, Amount: 1, Currency: "CNY", User: "1", At: evt.OccurredAt})
	must(e)
	must(svc.ConsumePaid(ctx, evt))
	must(svc.ConsumePaid(ctx, evt))
	count("inbox_events WHERE event_type='OrderPaid'", 1)
	if v := q(); v.Sold != 1 || v.Available != 4 {
		t.Fatal(v)
	}
	exec("CREATE TRIGGER reject_limit BEFORE UPDATE ON seckill_limit_operation FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	if _, e = limits.PurchaseLimit(ctx, h.RequestNo, paid.OrderNo); e == nil {
		t.Fatal("missing limit failure")
	}
	exec("DROP TRIGGER reject_limit")
	b, e := limits.QueryBalance(ctx, key)
	must(e)
	if b.Reserved != 2 || b.Purchased != 0 {
		t.Fatal(b)
	}
	v, e := svc.QueryReservation(ctx, h.RequestNo)
	must(e)
	if v.Status != inv.Confirmed {
		t.Fatal(v)
	}
	_, e = limits.PurchaseLimit(ctx, h.RequestNo, paid.OrderNo)
	must(e)
	_, e = limits.PurchaseLimit(ctx, h.RequestNo, paid.OrderNo)
	must(e)
	if _, e = limits.PurchaseLimit(ctx, h.RequestNo, "other"); !errors.Is(e, sk.ErrConflict) {
		t.Fatal(e)
	}
	var extra string
	must(db.GetContext(ctx, &extra, "SELECT request_no FROM seckill_limit_operation WHERE status='HELD'"))
	_, e = limits.ReleaseLimit(ctx, extra, "")
	must(e)
	b, e = limits.QueryBalance(ctx, key)
	must(e)
	if b.Reserved != 0 || b.Purchased != 1 {
		t.Fatal(b)
	}
	h.RequestNo = "race"
	_, e = limits.HoldLimit(ctx, h)
	must(e)
	only(parallelInv(10, func(i int) error {
		if i%2 == 0 {
			_, e := limits.ReleaseLimit(ctx, "race", "race-order")
			return e
		}
		_, e := limits.PurchaseLimit(ctx, "race", "race-order")
		return e
	}), 5, sk.ErrTerminal)
	b, e = limits.QueryBalance(ctx, key)
	must(e)
	if b.Reserved != 0 || b.Purchased > 2 || b.Purchased < 1 {
		t.Fatal(b)
	}
	stop, e := svc.StopReturn(ctx, k, 7)
	must(e)
	inFlight, e := svc.ReserveQuota(ctx, request(31))
	must(e)
	drain, e := svc.DrainQuota(ctx, k, 7)
	must(e)
	receipt, e := svc.ReleaseQuota(ctx, decision(inFlight))
	must(e)
	if receipt.ReturnTo != "STOCK" {
		t.Fatal(receipt)
	}
	if again, e := svc.StopReturn(ctx, k, 7); e != nil || again != stop {
		t.Fatal(again, e)
	}
	if again, e := svc.DrainQuota(ctx, k, 7); e != nil || again != drain {
		t.Fatal(again, e)
	}
	if _, e = svc.DrainQuota(ctx, k, 8); !errors.Is(e, inv.ErrConflict) {
		t.Fatal(e)
	}
	if v := q(); v.Status != inv.QuotaDrained || v.Released != 4 || v.Sold != 1 || v.Available+v.Reserved != 0 {
		t.Fatal(v)
	}
	for _, sql := range []string{
		"UPDATE seckill_user_quota SET purchased_qty=4294967295",
		"UPDATE inventory_seckill_quota SET sold_quota=18446744073709551615",
		"INSERT INTO seckill_user_quota(session_id,sku_id,user_id,limit_qty,reserved_qty) VALUES(9,9,9,1,2)",
		"INSERT INTO inventory_seckill_quota(session_id,sku_id,total_quota,available_quota) VALUES(9,9,1,2)"} {
		var m *mysql.MySQLError
		if _, e = db.ExecContext(ctx, sql); !errors.As(e, &m) || m.Number != 1644 {
			t.Fatal("expected trigger rejection", sql, e)
		}
	}
	_, e = adjust(svc, "extra", change(2, math.MaxInt64))
	must(e)
	k.SKU = 2
	_, e = svc.AllocateQuota(ctx, k, math.MaxUint64-1)
	must(e)
	_, e = svc.StopReturn(ctx, k, 77)
	must(e)
	_, e = svc.DrainQuota(ctx, k, 77)
	must(e)
	invStock(t, svc, 2, math.MaxUint64-1, math.MaxUint64-1, 0, 0)
	checks, e := (invdb.Store{DB: db.DB}).InventoryPage(ctx, 0, 32)
	must(e)
	if len(checks) != 2 || !checks[0].Valid || !checks[1].Valid {
		t.Fatal(checks)
	}
	count("inventory_seckill_quota q WHERE q.version<>(SELECT COUNT(*) FROM inventory_seckill_ledger l WHERE l.session_id=q.session_id AND l.sku_id=q.sku_id)", 0)
	count("inventory_seckill_ledger a JOIN inventory_seckill_ledger b ON b.session_id=a.session_id AND b.sku_id=a.sku_id AND b.version=a.version+1 WHERE a.available_after<>b.available_before OR a.reserved_after<>b.reserved_before OR a.sold_after<>b.sold_before OR a.released_after<>b.released_before", 0)
	count("inventory_stock s WHERE seckill_locked_stock<>(SELECT SUM(available_quota+reserved_quota) FROM inventory_seckill_quota q WHERE q.sku_id=s.sku_id)", 0)
}
