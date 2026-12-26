//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"ordersys/internal/modules/audit"
	inv "ordersys/internal/modules/inventory/api"
	app "ordersys/internal/modules/inventory/application"
	httpinv "ordersys/internal/modules/inventory/transport/http"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
	"os"
	"strings"
	"testing"
	"time"
)

func invService(t *testing.T, f *riskFixture) *app.Service {
	t.Helper()
	s, e := app.New(context.Background(), f.db.DB, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func change(id uint64, n int64) inv.Change {
	return inv.Change{SKU: id, Warehouse: "DEFAULT", Delta: n}
}
func adjust(s *app.Service, no string, items ...inv.Change) (bool, error) {
	return s.Adjust(context.Background(), inv.Actor{AdminID: 1, RequestID: "req", TraceID: "trace"}, inv.Adjustment{No: no, Reason: "盘点", Items: items})
}
func reserve(no string, ids ...uint64) inv.ReserveRequest {
	r := inv.ReserveRequest{BizType: inv.Normal, BizNo: no, UserID: 1}
	for _, id := range ids {
		r.Items = append(r.Items, inv.Line{SKU: id, Warehouse: "DEFAULT", Quantity: 1})
	}
	return r
}
func invCount(t *testing.T, f *riskFixture, q string, want int) {
	t.Helper()
	var got int
	if e := f.db.Get(&got, "SELECT COUNT(*) FROM "+q); e != nil || got != want {
		t.Fatalf("%s: %d want %d %v", q, got, want, e)
	}
}
func invStock(t *testing.T, s *app.Service, id, total, a, r, sold uint64) {
	t.Helper()
	v, e := s.GetStock(context.Background(), id)
	if e != nil || v.Total != total || v.Available != a || v.Reserved != r || v.Sold != sold || v.Locked != 0 {
		t.Fatalf("stock %d %+v %v", id, v, e)
	}
}
func parallelInv(n int, fn func(int) error) []error {
	start := make(chan struct{})
	done := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) { <-start; done <- fn(i) }(i)
	}
	close(start)
	errs := make([]error, n)
	for i := range errs {
		errs[i] = <-done
	}
	return errs
}
func TestInventoryConcurrent(t *testing.T) {
	f := newRisk(t)
	s := invService(t, f)
	ctx := context.Background()
	for _, e := range parallelInv(8, func(i int) error { _, e := adjust(s, "init", change(2, 4), change(1, 1)); return e }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	if ok, e := adjust(s, "init", change(1, 1), change(2, 4)); ok || e != nil {
		t.Fatal(ok, e)
	}
	if _, e := adjust(s, "init", change(1, 2)); !errors.Is(e, inv.ErrConflict) {
		t.Fatal(e)
	}
	invCount(t, f, "inventory_adjustment", 1)
	invCount(t, f, "inventory_ledger", 2)
	invCount(t, f, "outbox_events WHERE producer='inventory'", 1)
	wins := 0
	for _, e := range parallelInv(10, func(i int) error { _, e := s.Reserve(ctx, reserve(fmt.Sprintf("order%d", i), 1)); return e }) {
		if e == nil {
			wins++
		} else if !errors.Is(e, inv.ErrInsufficient) {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	invStock(t, s, 1, 1, 0, 1, 0)
	invCount(t, f, "inventory_reservation", 1)
	for _, e := range parallelInv(6, func(i int) error { _, e := s.Reserve(ctx, reserve("repeat", 2)); return e }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	v, e := s.GetReservation(ctx, inv.Normal, "repeat")
	if e != nil || v.Status != "RESERVED" || len(v.Items) != 1 {
		t.Fatal(v, e)
	}
	if _, e = s.Reserve(ctx, reserve("repeat", 1)); !errors.Is(e, inv.ErrConflict) {
		t.Fatal(e)
	}
	invStock(t, s, 2, 4, 3, 1, 0)
	ok := 0
	for _, e = range parallelInv(10, func(i int) error {
		if i%2 == 0 {
			return s.Confirm(ctx, v.No)
		}
		return s.Release(ctx, v.No)
	}) {
		if e == nil {
			ok++
		} else if !errors.Is(e, inv.ErrTerminal) {
			t.Fatal(e)
		}
	}
	if ok != 5 {
		t.Fatal(ok)
	}
	v, e = s.Reserve(ctx, reserve("repeat", 2))
	if e != nil {
		t.Fatal(e)
	}
	if v.Status == inv.Confirmed {
		invStock(t, s, 2, 4, 3, 0, 1)
	} else if v.Status == inv.Released {
		invStock(t, s, 2, 4, 4, 0, 0)
	} else {
		t.Fatal(v)
	}
	invCount(t, f, "inventory_ledger WHERE biz_no='repeat'", 2)
	invCount(t, f, "inventory_ledger WHERE total_after<>available_after+reserved_after+sold_after+locked_after", 0)
}
func TestInventoryRollbackAndBounds(t *testing.T) {
	f := newRisk(t)
	s := invService(t, f)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, e := f.db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{"INSERT INTO inventory_stock(sku_id,total_stock) VALUES(99,1)", "INSERT INTO inventory_adjustment_item VALUES('bad','DEFAULT',1,0)"} {
		if _, e := f.db.Exec(q); e == nil {
			t.Fatal(q)
		}
	}
	if _, e := adjust(s, "stock", change(1, 10), change(2, 1)); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec("UPDATE inventory_stock SET total_stock=0 WHERE sku_id=1"); e == nil {
		t.Fatal("stock trigger")
	}
	if _, e := adjust(s, "short", change(1, -1), change(2, -2)); !errors.Is(e, inv.ErrInsufficient) {
		t.Fatal(e)
	}
	if _, e := s.Reserve(ctx, reserve("short", 3, 1)); !errors.Is(e, inv.ErrInsufficient) {
		t.Fatal(e)
	}
	if _, e := s.GetReservation(ctx, inv.Normal, "short"); !errors.Is(e, inv.ErrMissing) {
		t.Fatal(e)
	}
	invStock(t, s, 1, 10, 10, 0, 0)
	exec("CREATE TRIGGER test_fail BEFORE INSERT ON inventory_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger fault'")
	if _, e := s.Reserve(ctx, reserve("fault", 1)); e == nil {
		t.Fatal("ledger failure ignored")
	}
	if _, e := adjust(s, "fault", change(1, 1)); e == nil {
		t.Fatal("adjust failure ignored")
	}
	exec("DROP TRIGGER test_fail")
	invStock(t, s, 1, 10, 10, 0, 0)
	invCount(t, f, "inventory_reservation", 0)
	invCount(t, f, "inventory_adjustment", 1)
	v, e := s.Reserve(ctx, reserve("sale", 2, 1))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec("UPDATE inventory_reservation_item SET quantity=0 WHERE sku_id=1"); e == nil {
		t.Fatal("item trigger")
	}
	if _, e = f.db.Exec("INSERT INTO inventory_reservation_item(reservation_id,sku_id,quantity,source_type) SELECT id,3,1000,'NORMAL' FROM inventory_reservation"); e == nil {
		t.Fatal("item trigger")
	}
	if _, e = f.db.Exec("UPDATE inventory_adjustment_item SET delta=0 WHERE sku_id=1"); e == nil {
		t.Fatal("delta trigger")
	}
	exec("CREATE TRIGGER test_fail BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='outbox fault'")
	if e = s.Release(ctx, v.No); e == nil {
		t.Fatal("release must rollback")
	}
	if _, e = adjust(s, "fault", change(1, 1)); e == nil {
		t.Fatal("audit must rollback")
	}
	invStock(t, s, 1, 10, 9, 1, 0)
	invStock(t, s, 2, 1, 0, 1, 0)
	exec("DROP TRIGGER test_fail")
	for i := 0; i < 2; i++ {
		if e = s.Release(ctx, v.No); e != nil {
			t.Fatal(e)
		}
	}
	invStock(t, s, 1, 10, 10, 0, 0)
	invStock(t, s, 2, 1, 1, 0, 0)
	invCount(t, f, "outbox_events WHERE event_type='InventoryReservationReleased'", 1)
	v, e = s.Reserve(ctx, reserve("paid", 1))
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Confirm(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	if e = s.Release(ctx, v.No); !errors.Is(e, inv.ErrTerminal) {
		t.Fatal(e)
	}
	invStock(t, s, 1, 10, 9, 0, 1)
	for i, n := range []int64{math.MaxInt64, math.MaxInt64, 1} {
		if _, e = adjust(s, fmt.Sprint(i), change(3, n)); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = adjust(s, "overflow", change(3, 1)); !errors.Is(e, inv.ErrOverflow) {
		t.Fatal(e)
	}
	invStock(t, s, 3, math.MaxUint64, math.MaxUint64, 0, 0)
	if _, e = adjust(s, "minimum", change(3, math.MinInt64)); e != nil {
		t.Fatal(e)
	}
	invStock(t, s, 3, math.MaxInt64, math.MaxInt64, 0, 0)
}
func TestInventoryManagement(t *testing.T) {
	p := catalogTest(t)
	ctx := context.Background()
	s := invService(t, p.riskFixture)
	a, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	httpinv.Register(adminhttp.Authenticated(p.http, a), s, a)
	cr := ad.Credentials{Account: "inventory_admin", Password: "strong-password-123"}
	if _, e = a.Manage(ctx, p.root, ad.Change{Operation: "create", Credentials: cr, Roles: []string{"INVENTORY_OPERATOR"}}); e != nil {
		t.Fatal(e)
	}
	token, e := a.Login(ctx, cr, ad.Meta{RequestID: "inventory-login", IP: "192.0.2.8"})
	if e != nil {
		t.Fatal(e)
	}
	wire := map[string]json.RawMessage{}
	check := func(auth, path, body string, status int) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := p.call(auth, method, adminPath+"inventory/"+path, body)
		if w.Code != status {
			t.Fatalf("%s got %d want %d %s", path, w.Code, status, w.Body.String())
		}
		wire[strings.Split(path, "?")[0]+" "+fmt.Sprint(status)] = w.Body.Bytes()
	}
	const body = `{"adjustment_no":"A","reason":"盘点","items":[{"sku_id":"1","warehouse_code":"DEFAULT","delta":3}]}`
	check("", "stocks", "", 401)
	check(p.operator, "stocks?sku_id=999", "", 200)
	var empty struct {
		Data struct {
			Items []inv.Stock
			Total int
		}
	}
	if err := json.Unmarshal(wire["stocks 200"], &empty); err != nil || empty.Data.Items == nil || len(empty.Data.Items) != 0 || empty.Data.Total != 0 {
		t.Fatal("expected empty stock page", err)
	}
	if _, err := s.GetStock(ctx, 999); !errors.Is(err, inv.ErrMissing) {
		t.Fatal("missing stock", err)
	}
	check(p.operator, "reservations?page=0", "", 400)
	check("", "reservations", "", 401)
	check(p.operator, "adjustments", body, 403)
	check("", "adjustments", body, 401)
	check(p.auditor, "adjustments", body, 403)
	check(p.root, "adjustments", strings.Replace(body, "盘点", " ", 1), 400)
	check(token.AccessToken, "adjustments", body, 201)
	check(token.AccessToken, "adjustments", body, 200)
	check(token.AccessToken, "adjustments", strings.Replace(body, ":3", ":4", 1), 409)
	check(p.root, "stocks?sku_id=1&warehouse_code=DEFAULT", "", 200)
	check(p.auditor, "stocks?page=0", "", 400)
	check(p.auditor, "stocks?sku_id=1", "", 200)
	v, e := s.Reserve(ctx, reserve("O1", 1))
	if e != nil {
		t.Fatal(e)
	}
	check(token.AccessToken, "reservations?order_no=O1", "", 200)
	check(p.root, "adjustments", strings.Replace(strings.Replace(body, "\"A\"", "\"B\"", 1), ":3", ":-3", 1), 409)
	if e = s.Release(ctx, v.No); e != nil {
		t.Fatal(e)
	}
	invStock(t, s, 1, 3, 3, 0, 0)
	audits, e := audit.New(ctx, p.db.DB, time.Second*5)
	if e != nil {
		t.Fatal(e)
	}
	mq, q := broker(t)
	if e = mq.DeclareSubscription(ctx, q, "audit.operation.recorded.v1"); e != nil {
		t.Fatal(e)
	}
	if e = mq.DeclareSubscription(ctx, q, "inventory.reservation.released.v1"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: p.db.DB, Timeout: time.Second * 5}, Publisher: mq, Owner: "inventory-test", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 50, MaxAttempts: 10}
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	for {
		handled, err := mq.ConsumeOne(ctx, q, func(ctx context.Context, v event.Envelope) error {
			if v.Producer == "inventory" {
				wire[v.EventType] = mustJSON(t, v)
			}
			if v.EventType == "InventoryReservationReleased" {
				return nil
			}
			if e := audits.Consume(ctx, v); e != nil {
				return e
			}
			return audits.Consume(ctx, v)
		})
		if err != nil {
			t.Fatal(err)
		}
		if !handled {
			break
		}
	}
	if len(wire["InventoryReservationReleased"]) == 0 || len(wire["AdminOperationRecorded"]) == 0 {
		t.Fatal("missing inventory events")
	}
	invCount(t, p.riskFixture, "audit_operation_log WHERE module='inventory' AND operator_id=4 AND action='inventory.adjust' AND reason='盘点'", 1)
	for _, no := range []string{"max1", "max2"} {
		if _, err := adjust(s, no, change(2, math.MaxInt64)); err != nil {
			t.Fatal(err)
		}
	}
	check(p.root, "adjustments", strings.NewReplacer(`"A"`, `"overflow"`, `"1"`, `"2"`).Replace(body), 422)
	invStock(t, s, 2, math.MaxUint64-1, math.MaxUint64-1, 0, 0)
	if _, err := p.db.Exec("CREATE TRIGGER test_ledger_fault BEFORE INSERT ON inventory_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger fault'"); err != nil {
		t.Fatal(err)
	}
	check(token.AccessToken, "adjustments", strings.Replace(body, `"A"`, `"failed"`, 1), 503)
	invStock(t, s, 1, 3, 3, 0, 0)
	invCount(t, p.riskFixture, "inventory_adjustment WHERE adjustment_no='failed'", 0)
	if file := os.Getenv("ORDERSYS_INVENTORY_FIXTURES"); file != "" {
		if e = os.WriteFile(file, mustJSON(t, wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}
