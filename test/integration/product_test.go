//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/audit"
	"ordersys/internal/modules/product/application"
	db "ordersys/internal/modules/product/infrastructure"
	producthttp "ordersys/internal/modules/product/transport/http"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type catalog struct {
	*riskFixture
	service                 *application.Service
	http                    *gin.Engine
	root, operator, auditor string
	wire                    map[string]json.RawMessage
}

func catalogTest(t *testing.T) *catalog {
	return catalogTestWithAuthTimeout(t, 10*time.Second)
}

func catalogTestWithAuthTimeout(t *testing.T, timeout time.Duration) *catalog {
	f := newRisk(t)
	ctx := context.Background()
	a, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("m", 32)), f.svc, timeout)
	if e != nil {
		t.Fatal(e)
	}
	p := &catalog{riskFixture: f, http: gin.New(), wire: map[string]json.RawMessage{}}
	for i, role := range []string{"SUPER_ADMIN", "PRODUCT_OPERATOR", "AUDITOR"} {
		cr := ad.Credentials{Account: fmt.Sprintf("product_user%d", i), Password: "strong-password-123"}
		change := ad.Change{Operation: "create", Credentials: cr, Roles: []string{role}}
		if i == 0 {
			change.Operation = "bootstrap"
			change.Roles = nil
		}
		if _, e = a.Manage(ctx, p.root, change); e != nil {
			t.Fatal(e)
		}
		toks, e := a.Login(ctx, cr, ad.Meta{RequestID: "product-login", IP: fmt.Sprintf("192.0.2.%d", i+1)})
		if e != nil {
			t.Fatal(e)
		}
		*([]*string{&p.root, &p.operator, &p.auditor}[i]) = toks.AccessToken
	}
	p.service, e = application.New(ctx, f.db.DB, 10*time.Second, db.Cache{Client: f.r, Prefix: f.prefix + "catalog:", Warn: func(string, uint64) {}})
	if e != nil {
		t.Fatal(e)
	}
	producthttp.Register(p.http, p.service, a)
	return p
}

const adminPath = "/admin/api/v1/"
const publicPath = "/api/v1/"
const catBody = `{"category_code":"A","parent_id":null,"name":"root","reason":"create"}`
const spuBody = `{"category_id":"1","name":"tea","images":["https://a.test/1","https://a.test/2"],"reason":"create"}`
const skuBody = `{"sku_code":"B","sku_name":"small","sale_price":100,"market_price":0,"currency":"CNY","attributes":{"color":"red"},"reason":"create"}`
const why = `{"reason":"change"}`

func (p *catalog) call(token, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Trace-ID", "trace-product")
	w := httptest.NewRecorder()
	p.http.ServeHTTP(w, r)
	return w
}
func (p *catalog) check(t *testing.T, method, path, body string, status int) string {
	t.Helper()
	token := p.operator
	if strings.HasPrefix(path, publicPath) {
		token = ""
	}
	w := p.call(token, method, path, body)
	if w.Code != status {
		t.Fatalf("%s %s want %d got %d %s", method, path, status, w.Code, w.Body.String())
	}
	path = strings.Split(path, "?")[0]
	for _, route := range p.http.Routes() {
		parts := strings.Split(route.Path, "/")
		actual := strings.Split(path, "/")
		if route.Method != method || len(parts) != len(actual) {
			continue
		}
		ok := true
		for i, v := range parts {
			if strings.HasPrefix(v, ":") {
				parts[i] = "{" + v[1:] + "}"
			} else if v != actual[i] {
				ok = false
			}
		}
		if ok {
			p.wire[method+" "+strings.Join(parts, "/")+fmt.Sprint(" ", status)] = append([]byte(nil), w.Body.Bytes()...)
			break
		}
	}
	return w.Body.String()
}
func (p *catalog) seed(t *testing.T) {
	t.Helper()
	p.check(t, "POST", adminPath+"categories", catBody, 201)
	p.check(t, "POST", adminPath+"products", spuBody, 201)
	p.check(t, "POST", adminPath+"products/1/publish", why, 409)
	p.check(t, "POST", adminPath+"products/1/skus", skuBody, 201)
	p.check(t, "POST", adminPath+"products/1/publish", why, 200)
}
func TestProductHTTPAndAudit(t *testing.T) {
	p := catalogTest(t)
	ctx := context.Background()
	for _, v := range []struct {
		token  string
		status int
	}{{"", 401}, {"invalid", 401}, {p.auditor, 403}, {p.root, 404}} {
		for _, m := range []string{"GET", "PATCH"} {
			w := p.call(v.token, m, adminPath+"products/999", `{"reason":"test","name":"missing"}`)
			if w.Code != v.status {
				t.Fatal(m, w.Code)
			}
		}
	}
	for _, route := range p.http.Routes() {
		path := strings.NewReplacer(":category_id", "999", ":sku_id", "999", ":product_id", "999").Replace(route.Path)
		if strings.HasPrefix(path, adminPath) {
			for _, v := range []struct {
				token  string
				status int
			}{{"", 401}, {p.auditor, 403}} {
				if w := p.call(v.token, route.Method, path, "{}"); w.Code != v.status {
					t.Fatal(route.Path, w.Code)
				}
			}
		}
		if w := p.call(p.operator, route.Method, path+"?extra=1", "{}"); w.Code != 400 {
			t.Fatal(route.Path, w.Code)
		}
		if strings.Contains(path, "999") {
			body := why
			switch {
			case route.Method == "PATCH" && strings.Contains(path, "skus"):
				body = `{"sku_name":"x","reason":"x"}`
			case route.Method == "PATCH":
				body = `{"name":"x","reason":"x"}`
			case route.Method == "POST" && strings.HasSuffix(path, "skus"):
				body = skuBody
			}
			if w := p.call(p.operator, route.Method, path, body); w.Code != 404 {
				t.Fatal(path, w.Code)
			}
		}
	}
	p.seed(t)
	for _, path := range []string{"categories", "categories/1", "products?status=ON_SALE", "products/1", "products/1/skus", "skus/1"} {
		p.check(t, "GET", adminPath+path, "", 200)
	}
	for _, path := range []string{"categories", "products?sort=price_desc&keyword=tea&category_id=1", "products/1", "skus/1"} {
		p.check(t, "GET", publicPath+path, "", 200)
	}
	p.check(t, "GET", publicPath+"products?sort=raw", "", 400)
	p.check(t, "POST", adminPath+"categories", catBody, 409)
	p.check(t, "POST", adminPath+"products/1/skus", skuBody, 409)
	p.check(t, "PATCH", adminPath+"categories/1", `{"name":"changed","reason":"rename"}`, 200)
	p.check(t, "PATCH", adminPath+"products/1", `{"name":"`+strings.Repeat("茶", 255)+`","reason":"rename","images":[],"subtitle":"s"}`, 200)
	p.check(t, "PATCH", adminPath+"products/1", `{"subtitle":null,"reason":"clear"}`, 200)
	p.check(t, "PATCH", adminPath+"products/1", `{"status":"DRAFT","reason":"bad"}`, 400)
	p.check(t, "PATCH", adminPath+"skus/1", `{"sale_price":120,"reason":"price"}`, 200)
	body := p.check(t, "GET", publicPath+"products/1", "", 200)
	for _, x := range []string{`"sale_price":120`, `"images":[]`, `"subtitle":null`} {
		if !strings.Contains(body, x) {
			t.Fatal(x)
		}
	}
	views, e := p.service.GetSKUViews(ctx, []uint64{1, 22}, false)
	if e != nil || len(views) != 1 || views[1].SalePrice != 120 || !views[1].Available || views[1].MainImage != nil {
		t.Fatal(views, e)
	}
	p.check(t, "POST", adminPath+"products/1/publish", why, 200)
	for i := 0; i < 2; i++ {
		p.check(t, "POST", adminPath+"products/1/unpublish", why, 200)
	}
	p.check(t, "GET", publicPath+"products/1", "", 404)
	p.check(t, "GET", publicPath+"skus/1", "", 404)
	views, e = p.service.GetSKUViews(ctx, []uint64{1}, true)
	if e != nil || len(views) != 1 || views[1].Available {
		t.Fatal(views, e)
	}
	views, e = p.service.GetSKUViews(ctx, []uint64{1}, false)
	if e != nil || len(views) != 0 {
		t.Fatal(views, e)
	}
	audits, e := audit.New(ctx, p.db.DB, 5*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	mq, queue := broker(t)
	if e = mq.DeclareSubscription(ctx, queue, "audit.operation.recorded.v1"); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: p.db.DB, Timeout: time.Second}, Publisher: mq, Owner: "product-test", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 50, MaxAttempts: 10}
	// Drain the three administrator setup events, fail the first product publish, then recover.
	relay.Batch = 3
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	offline := mq
	offline.URL = "amqp://127.0.0.1:1/"
	relay.Publisher = offline
	relay.Batch = 1
	if e = relay.Once(ctx); e == nil {
		t.Fatal("broker outage not detected")
	}
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM outbox_events WHERE status='RETRY_WAIT' AND producer='product'")
	relay.Publisher = mq
	relay.Batch = 50
	time.Sleep(10 * time.Millisecond)
	if e = relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	actions := map[string]int{}
	for {
		handled, e := mq.ConsumeOne(ctx, queue, func(ctx context.Context, v event.Envelope) error {
			if e := audits.Consume(ctx, v); e != nil {
				return e
			}
			if v.Producer == "product" {
				var meta struct {
					Action string `json:"action"`
				}
				if e := json.Unmarshal(v.Payload, &meta); e != nil {
					return e
				}
				actions[meta.Action]++
				p.wire["event "+meta.Action] = mustJSON(t, v)
				if v.TraceID != "trace-product" {
					t.Error("trace")
				}
				return audits.Consume(ctx, v)
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		if !handled {
			break
		}
	}
	var n int
	if e = p.db.Get(&n, "SELECT COUNT(*) FROM audit_operation_log WHERE module='product' AND operator_id=2"); e != nil || n != 11 || len(actions) != 8 || actions["product.publish"] != 2 || actions["product.unpublish"] != 2 {
		t.Fatal(n, actions, e)
	}
	if e = p.db.Get(&n, "SELECT COUNT(*) FROM audit_operation_log WHERE action='sku.update' AND before_data->'$.sale_price'=100 AND after_data->'$.sale_price'=120"); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if path := os.Getenv("ORDERSYS_PRODUCT_FIXTURES"); path != "" {
		if e = os.WriteFile(path, mustJSON(t, p.wire), 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func (p *catalog) race(t *testing.T, requests ...[3]string) []int {
	t.Helper()
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]int, len(requests))
	for i, v := range requests {
		wg.Add(1)
		go func(i int, v [3]string) {
			defer wg.Done()
			<-start
			results[i] = p.call(p.operator, v[0], adminPath+v[1], v[2]).Code
		}(i, v)
	}
	close(start)
	wg.Wait()
	return results
}
