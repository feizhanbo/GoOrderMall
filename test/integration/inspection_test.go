//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"ordersys/internal/inspection"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	inv "ordersys/internal/modules/inventory/api"
	invdb "ordersys/internal/modules/inventory/infrastructure"
	"ordersys/internal/modules/payment/mock"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/recovery"
	"os"
	"strings"
	"testing"
	"time"
)

func TestInspection(t *testing.T) {
	p, _, o, pay, ch, _ := paymentSetupWithAuthTimeout(t, 45*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	auth, e := admin.New(ctx, p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 45*time.Second)
	must(e)
	p.http = gin.New()
	for i, role := range []string{"SUPER_ADMIN", "PRODUCT_OPERATOR", "AUDITOR"} {
		cr := ad.Credentials{Account: fmt.Sprintf("product_user%d", i), Password: "strong-password-123"}
		change := ad.Change{Operation: "create", Credentials: cr, Roles: []string{role}}
		if i == 0 {
			change.Operation = "bootstrap"
			change.Roles = nil
		}
		if _, e = auth.Manage(ctx, p.root, change); e != nil {
			t.Fatal(e)
		}
		toks, e := auth.Login(ctx, cr, ad.Meta{RequestID: "product-login", IP: fmt.Sprintf("192.0.2.%d", i+1)})
		if e != nil {
			t.Fatal(e)
		}
		*([]*string{&p.root, &p.operator, &p.auditor}[i]) = toks.AccessToken
	}
	s := recovery.Store{DB: p.db.DB, Timeout: 5 * time.Second}
	recovery.Register(adminhttp.Authenticated(p.http, auth), s, auth)
	scan := inspection.Scanner{Orders: o.Store, Inventory: invdb.Store{DB: p.db.DB}, Payments: pay.Store, Journal: s, Timeout: 5 * time.Second}
	run := func(stream string) {
		t.Helper()
		p.exec(t, "UPDATE inspection_cursor SET next_at=UTC_TIMESTAMP(3) WHERE stream='"+stream+"'")
		for {
			more, e := scan.Once(ctx, stream)
			must(e)
			if !more {
				break
			}
		}
	}
	count := func(q string, w int) { t.Helper(); invCount(t, p.riskFixture, q, w) }
	no := payable(t, o, "inspect")
	m, _, e := pay.Create(ctx, 1, no, "inspect")
	must(e)
	_, _, e = ch.Trigger(ctx, mock.Actor{ID: 1, Request: "inspect"}, m.No, "unknown", mock.Scenario{Kind: "UNKNOWN", Reason: "test"})
	must(e)
	_, e = pay.Verify(ctx, m.No)
	must(e)
	_, _, e = o.Cancel(ctx, 1, no, submitKey, "", "inspect")
	must(e)
	run("inventory")
	run("order")
	count("inspection_issue", 0)
	p.exec(t, "UPDATE order_status_log SET created_at=UTC_TIMESTAMP(3)-INTERVAL 31 MINUTE WHERE to_status='CLOSING'")
	p.exec(t, "UPDATE payment_order SET amount=amount+1")
	p.exec(t, "UPDATE order_main SET refunded_amount=1")
	p.exec(t, "UPDATE inventory_stock SET available_stock=available_stock+1,total_stock=total_stock+1 WHERE sku_id=1")
	run("order")
	run("inventory")
	count("inspection_issue WHERE status='WATCH'", 3)
	count("inspection_issue WHERE status='OPEN' AND rule_code='LONG_CLOSING'", 1)
	run("order")
	run("inventory")
	run("inventory")
	count("inspection_issue WHERE status='OPEN'", 4)
	count("inspection_history WHERE status='OPEN'", 4)
	count("payment_order WHERE status='UNKNOWN'", 1)
	count("inventory_reservation WHERE status='RESERVED'", 1)
	count("inventory_ledger WHERE operation_type='RELEASE'", 0)
	var id string
	must(p.db.Get(&id, "SELECT id FROM inspection_issue WHERE rule_code='STOCK_LEDGER'"))
	assertPlatformAlert(t, p.db.DB, "I"+id, "OPEN")
	path := adminPath + "inspections"
	call := func(token, suffix, body string, key int) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path+suffix, strings.NewReader(body)).WithContext(ctx)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if key > 0 {
			req.Header.Set("Idempotency-Key", fmt.Sprintf("12345678-1234-4234-8234-%012d", key))
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.http.ServeHTTP(w, req)
		return w
	}
	wire := map[string]json.RawMessage{}
	check := func(token, suffix, body string, key, want int) string {
		t.Helper()
		w := call(token, suffix, body, key)
		if w.Code != want {
			t.Fatalf("%s got %d %s want %d", suffix, w.Code, w.Body.String(), want)
		}
		if want < 300 {
			wire[fmt.Sprintf("%s-%d", suffix, want)] = w.Body.Bytes()
		}
		return w.Body.String()
	}

	detail := "/" + id
	post := detail + "/recheck"
	check("", "", "", 0, 401)
	check(p.auditor, detail, "", 0, 403)
	check(p.operator, post, why, 1, 403)
	check(p.root, "", "", 0, 200)
	check(p.root, post, "{}", 1, 400)
	p.exec(t, "CREATE TRIGGER no_review BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail'")
	check(p.root, post, why, 1, 503)
	count("inspection_history WHERE status='RECHECK'", 0)
	p.exec(t, "DROP TRIGGER no_review")
	check(p.root, post, why, 1, 202)
	check(p.root, post, why, 1, 200)
	assertPlatformAlert(t, p.db.DB, "I"+id, "RECHECK")
	check(p.root, post, why, 2, 409)
	_, e = scan.Once(ctx, "inventory")
	must(e)
	count("inspection_issue WHERE status='OPEN' AND rule_code='STOCK_LEDGER'", 1)
	p.exec(t, "UPDATE inventory_stock SET available_stock=available_stock-1,total_stock=total_stock-1 WHERE sku_id=1")
	check(p.root, post, why, 2, 202)
	_, e = scan.Once(ctx, "inventory")
	must(e)
	count("inspection_issue WHERE status='RESOLVED'", 1)
	assertPlatformAlert(t, p.db.DB, "I"+id, "")
	check(p.root, post, why, 3, 409)
	check(p.root, detail, "", 0, 200)
	count("inspection_history WHERE admin_id IS NOT NULL", 2)
	var eventID string
	must(p.db.Get(&eventID, "SELECT event_id FROM outbox_events WHERE aggregate_type='InspectionReview' ORDER BY id LIMIT 1"))
	rec, e := outbox.Read(ctx, p.db.DB, time.Second, eventID)
	must(e)
	wire["event"], e = json.Marshal(rec.Envelope)
	must(e)
	if file := os.Getenv("ORDERSYS_INSPECTION_FIXTURES"); file != "" {
		b, e := json.Marshal(wire)
		must(e)
		must(os.WriteFile(file, b, 0600))
	}
	p.exec(t, "UPDATE inspection_cursor SET next_at=UTC_TIMESTAMP(3) WHERE stream='inventory'")
	cursor, _, e := s.Due(ctx, "inventory")
	must(e)
	expired, c := context.WithTimeout(ctx, time.Nanosecond)
	defer c()
	<-expired.Done()
	if _, e = scan.Once(expired, "inventory"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	_, e = scan.Once(ctx, "inventory")
	must(e)
	if !errors.Is(s.CommitPage(ctx, cursor, 0, nil), recovery.ErrConflict) {
		t.Fatal("stale cursor")
	}

	var changes []inv.Change
	for id := uint64(3); id <= 35; id++ {
		changes = append(changes, change(id, 1))
	}
	_, e = adjust(invService(t, p.riskFixture), "inspection-more", changes...)
	must(e)
	p.exec(t, "UPDATE inspection_cursor SET next_at=UTC_TIMESTAMP(3) WHERE stream='inventory'")
	more, e := scan.Once(ctx, "inventory")
	must(e)
	if !more {
		t.Fatal("missing next page")
	}
	count("inspection_cursor WHERE stream='inventory' AND after_id>0", 1)
	more, e = scan.Once(ctx, "inventory")
	must(e)
	if more {
		t.Fatal("unexpected next page")
	}
	count("inspection_cursor WHERE stream='inventory' AND after_id=0", 1)
	count("inspection_issue WHERE rule_code='STOCK_LEDGER'", 1)
}
