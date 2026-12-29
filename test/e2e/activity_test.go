//go:build integration

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestAdmissionWorker(t *testing.T)   { activityWorker(t, true, false) }
func TestActivityWorker(t *testing.T)    { activityWorker(t, false, false) }
func TestSeckillSettlement(t *testing.T) { activityWorker(t, true, true) }
func activityWorker(t *testing.T, admission, settlement bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	s := &suite{consume: settlement, admission: admission, seckill: true, T: t, ctx: ctx, client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	t.Cleanup(s.client.CloseIdleConnections)
	s.setup()
	s.workers(false)
	a, route, acts, id, address := s.sale(6, 3, 2)
	x := s.buyer("Alice_01", address)
	if s.expect(s.call(x.token, "GET", route, "", nil), 200)["status"] != "OPEN" {
		t.Fatal("expected open session")
	}
	if settlement {
		s.settleSeckill(x, route, a)
	} else if admission {
		key := s.key()
		payload := obj{"address_id": x.address, "session_version": "1", "sku_id": a, "quantity": 1}
		first := s.expect(s.call(x.token, "POST", route+"/requests", key, payload), 202)
		request := s.field(first, "request_no")
		if first["status"] != "ACCEPTED" {
			t.Fatal("missing acceptance")
		}
		result := s.expect(s.call(x.token, "GET", api+"seckill/requests/"+request, "", nil), 200)
		if result["status"] != "ACCEPTED" || result["order_no"] != nil {
			t.Fatal("unexpected order")
		}
		if s.expect(s.call(x.token, "POST", route+"/requests", key, payload), 200)["request_no"] != request {
			t.Fatal("duplicate")
		}
		s.wait("verify accepted", func() bool {
			return s.count("worker_tasks WHERE task_type='seckill.verify.v1' AND biz_key=? AND status='SUCCEEDED'", request) == 1
		})
	} else {
		// Unregistered Gin routes may use the plain-text 404 response.
		if r := s.call(x.token, "POST", route+"/requests", s.key(), obj{}); r.status != 404 {
			t.Fatalf("admission route enabled: %d", r.status)
		}
		if r := s.call(x.token, "GET", api+"seckill/requests/unknown", "", nil); r.status != 404 {
			t.Fatalf("query route enabled: %d", r.status)
		}
	}
	s.post(s.root, acts+"/"+id+"/disable", obj{"version": "3", "reason": "test"}, 200)
	s.expect(s.call(x.token, "GET", route, "", nil), 404)
	if settlement {
		reports := adminPath + "seckill/"
		s.expect(s.call("", "GET", reports+"requests", "", nil), 401)
		s.expect(s.call(s.root, "GET", reports+"requests?status=PREPARED", "", nil), 400)
		s.expect(s.call(s.root, "GET", reports+"sessions/99/metrics", "", nil), 404)
		metrics := s.expect(s.call(s.root, "GET", reports+"sessions/1/metrics", "", nil), 200)
		listing := s.expect(s.call(s.root, "GET", reports+"requests?session_id=1&status=ORDER_CREATED&page_size=1", "", nil), 200)
		if metrics["order_created"] != json.Number("2") || listing["total"] != json.Number("2") || len(listing["items"].([]any)) != 1 {
			s.Fatal("session reports")
		}
		if file := os.Getenv("ORDERSYS_RECOVERY_FIXTURES"); file != "" {
			raw, e := json.Marshal(map[string]obj{"Metrics": metrics, "Requests": listing})
			check(t, e)
			check(t, os.WriteFile(file, raw, 0600))
		}
		s.wait("drained", func() bool {
			return s.count("inventory_seckill_quota WHERE status='DRAINED' AND released_quota=2 AND sold_quota=1") == 1
		})
	}
	s.wait("activity audit", func() bool { return s.count("audit_operation_log WHERE module='seckill'") == 4 })
}

func (s *suite) settleSeckill(x buyer, route, sku string) {
	s.Helper()
	create := func() string {
		r := s.post(x.token, route+"/requests", obj{"address_id": x.address, "session_version": "1", "sku_id": sku, "quantity": 1}, 202)
		result := s.until(x, api+"seckill/requests/"+s.field(r, "request_no"), "ORDER_CREATED")
		no := s.field(result, "order_no")
		if s.count("order_item i JOIN order_main m ON m.id=i.order_id JOIN order_seckill_link l ON l.order_no=m.order_no WHERE m.order_no=? AND i.spu_no IS NULL AND i.sku_no IS NULL AND i.sku_id=? AND JSON_EXTRACT(l.command_snapshot,'$.sku_snapshot.attributes') IS NOT NULL", no, sku) != 1 {
			s.Fatal("frozen item")
		}
		detail := s.until(x, orders+"/"+no, "PENDING_PAYMENT")
		if detail["order_type"] != "SECKILL" || detail["payable_amount"] != json.Number("999") {
			s.Fatal("seckill snapshot")
		}
		return no
	}
	first := create()
	s.trigger("payments", s.payment(x, first), "SUCCESS")
	s.until(x, orders+"/"+first, "PAID")
	s.wait("quota sold", func() bool { return s.count("inventory_seckill_quota WHERE sold_quota=1") == 1 })
	s.wait("purchase limit", func() bool { return s.count("seckill_limit_operation WHERE status='PURCHASED'") == 1 })
	second := create()
	p := s.payment(x, second)
	s.trigger("payments", p, "UNKNOWN")
	s.until(x, api+"payments/"+p, "UNKNOWN")
	s.post(x.token, orders+"/"+second+"/cancel", obj{"reason": "test"}, 202)
	s.wait("unknown close", func() bool { return s.count("payment_gate WHERE order_no=? AND closing=1", second) == 1 })
	if s.count("seckill_limit_operation WHERE status='HELD'") != 1 || s.count("inventory_seckill_quota WHERE reserved_quota=1") != 1 {
		s.Fatal("released uncertain charge")
	}
	s.trigger("payments", p, "SUCCESS")
	s.until(x, orders+"/"+second, "CLOSED")
	s.wait("release limit", func() bool {
		return s.count("seckill_limit_operation WHERE status='RELEASED'") == 1 && s.count("worker_tasks WHERE task_type='seckill.return.v1' AND status='SUCCEEDED'") == 1
	})
	if s.count("inventory_seckill_quota WHERE sold_quota=1 AND available_quota=2 AND reserved_quota=0") != 1 {
		s.Fatal("wrong quota after close")
	}
}

func (s *suite) sale(stock, quota, limit int) (string, string, string, string, obj) {
	t := s.T
	b, e := os.ReadFile("../fixtures/trade.json")
	check(t, e)
	var f map[string]obj
	check(t, json.Unmarshal(b, &f))
	cat := s.field(s.post(s.root, adminPath+"categories", f["category"], 201), "category_id")
	f["product"]["category_id"] = cat
	product := s.field(s.post(s.root, adminPath+"products", f["product"], 201), "product_id")
	path := adminPath + "products/" + product
	a := s.field(s.post(s.root, path+"/skus", f["first"], 201), "sku_id")
	bID := s.field(s.post(s.root, path+"/skus", f["last"], 201), "sku_id")
	s.post(s.root, path+"/publish", obj{"reason": "publish"}, 200)
	adjust := obj{"adjustment_no": "E2E", "reason": "initial", "items": []obj{{"sku_id": a, "warehouse_code": "DEFAULT", "delta": stock}, {"sku_id": bID, "warehouse_code": "DEFAULT", "delta": 1}}}
	s.post(s.root, adminPath+"inventory/adjustments", adjust, 201)
	s.post(s.root, adminPath+"inventory/adjustments", adjust, 200)

	now := time.Now().UTC()
	start, end := now.Add(-time.Hour).Format("2006-01-02T15:04:05.000Z"), now.Add(time.Hour).Format("2006-01-02T15:04:05.000Z")
	acts := adminPath + "seckill/activities"
	id := s.field(s.post(s.root, acts, obj{"activity_no": "E2E", "name": "launch", "start_at": start, "end_at": end, "reason": "test"}, 201), "activity_id")
	s.post(s.root, adminPath+"seckill/sessions", obj{"activity_id": id, "version": "1", "session_no": "FIRST", "start_at": start, "end_at": end, "reason": "test", "items": []obj{{"sku_id": a, "planned_quota": quota, "per_user_limit": limit, "seckill_price": 999}}}, 201)
	no := s.field(s.post(s.root, acts+"/"+id+"/publish", obj{"version": "2", "reason": "test"}, 202), "task_no")
	s.wait("published", func() bool { return s.count("worker_tasks WHERE status='SUCCEEDED' AND task_no=?", no) == 1 })
	route := api + "seckill/sessions/1"
	return a, route, acts, id, f["address"]
}
