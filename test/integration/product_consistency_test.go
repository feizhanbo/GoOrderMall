//go:build integration

package integration

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	"net"
	db "ordersys/internal/modules/product/infrastructure"
	"ordersys/internal/modules/user"
	"ordersys/internal/platform/tasks"
	"strings"
	"testing"
	"time"
)

func (p *catalog) assertSQL(t *testing.T, want int, sql string) {
	t.Helper()
	var n int
	if e := p.db.Get(&n, sql); e != nil || n != want {
		t.Fatal(sql, n, e)
	}
}
func (p *catalog) exec(t *testing.T, q string) {
	t.Helper()
	if _, e := p.db.Exec(q); e != nil {
		t.Fatal(e)
	}
}
func TestProductCacheAndRollback(t *testing.T) {
	p := catalogTest(t)
	p.seed(t)
	ctx := context.Background()
	cache := p.service.Cache
	key := db.Key{ID: 1, Version: 2}
	name := cache.Prefix + "detail:1:v2"
	get := func() string { return p.check(t, "GET", publicPath+"products/1", "", 200) }
	get()
	old := cache.Get(ctx, key)
	if old == nil || old.Name != "tea" {
		t.Fatal("not cached")
	}
	if e := p.r.Set(ctx, name, "corrupt", time.Minute).Err(); e != nil {
		t.Fatal(e)
	}
	get()
	if cache.Get(ctx, key) == nil {
		t.Fatal("not repaired")
	}
	p.check(t, "PATCH", adminPath+"skus/1", `{"sale_price":18446744073709551615,"reason":"max"}`, 200)
	if !strings.Contains(get(), "18446744073709551615") {
		t.Fatal("stale price")
	}
	// Suspend a real cache fill after the old snapshot was obtained.
	resume, done := make(chan struct{}), make(chan struct{})
	go func() { <-resume; cache.Put(ctx, *old); close(done) }()
	p.check(t, "PATCH", adminPath+"products/1", `{"name":"new","reason":"rename"}`, 200)
	deleted := cache.Get(ctx, key) == nil
	close(resume)
	<-done
	if !deleted || cache.Get(ctx, key) == nil || !strings.Contains(get(), `"name":"new"`) {
		t.Fatal("late fill became current")
	}
	p.check(t, "PATCH", adminPath+"categories/1", `{"status":"DISABLED","reason":"hide"}`, 200)
	p.check(t, "GET", publicPath+"products/1", "", 404)
	p.check(t, "GET", publicPath+"skus/1", "", 404)
	p.check(t, "PATCH", adminPath+"categories/1", `{"status":"ENABLED","reason":"restore"}`, 200)
	get()
	// Use a private silent listener to force read deadlines without stopping test Redis.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	slow := redis.NewClient(&redis.Options{Addr: listener.Addr().String(), MaxRetries: -1, ReadTimeout: 40 * time.Millisecond, ContextTimeoutEnabled: true})
	defer slow.Close()
	p.service.Cache.Client = slow
	if !strings.Contains(get(), `"name":"new"`) {
		t.Fatal("deadline fallback")
	}

	bad := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 50 * time.Millisecond, ContextTimeoutEnabled: true})
	defer bad.Close()
	p.service.Cache.Client = bad
	warnings := 0
	p.service.Cache.Warn = func(string, uint64) { warnings++ }
	if !strings.Contains(get(), `"name":"new"`) {
		t.Fatal("no fallback")
	}
	p.check(t, "PATCH", adminPath+"products/1", `{"name":"recovered","reason":"rename"}`, 200)
	if warnings < 3 {
		t.Fatal("silent cache failure", warnings)
	}
	var payload []byte
	if e := p.db.Get(&payload, "SELECT payload FROM worker_tasks WHERE task_key='product:1:3'"); e != nil {
		t.Fatal(e)
	}
	task := tasks.Task{Payload: payload}
	if p.service.Cache.Registration().Handler(ctx, task) == nil {
		t.Fatal("failure swallowed")
	}
	p.service.Cache = cache
	k := db.Key{ID: 1, Version: 3}
	if cache.Get(ctx, k) == nil {
		t.Fatal("expected old version")
	}
	// Drive a real leased retry to completion before replaying the DEL.
	runCtx, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	reg := cache.Registration()
	reg.Concurrency = 1
	reg.Timeout = time.Second
	unavailable := cache
	unavailable.Client = bad
	reg.Handler = func(ctx context.Context, v tasks.Task) error {
		if v.Key == "product:1:3" && v.Attempts == 1 {
			return unavailable.Registration().Handler(ctx, v)
		}
		return cache.Registration().Handler(ctx, v)
	}
	runner := tasks.Runner{Store: tasks.Store{DB: p.db.DB, Timeout: time.Second}, Owner: "product-worker", Lease: 3 * time.Second, RenewInterval: time.Second, Poll: 10 * time.Millisecond, RetryInitial: time.Millisecond, RetryMax: time.Second, ShutdownTimeout: time.Second, Registrations: []tasks.Registration{reg}, Log: func(v tasks.Task, status string) {
		if v.Key == "product:1:3" && status == "succeeded" {
			stop()
		}
	}}
	if err = runner.Run(runCtx); err != nil {
		t.Fatal(err)
	}
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM worker_tasks WHERE task_key='product:1:3' AND status='SUCCEEDED' AND attempts=2")
	if cache.Get(ctx, k) != nil {
		t.Fatal("worker did not delete stale cache")
	}
	for i := 0; i < 2; i++ {
		if e := cache.Registration().Handler(ctx, task); e != nil {
			t.Fatal(e)
		}
	}
	if cache.Get(ctx, k) != nil || !strings.Contains(get(), "recovered") {
		t.Fatal("eviction")
	}
	for _, table := range []string{"outbox_events", "worker_tasks"} {
		p.exec(t, "CREATE TRIGGER reject_product BEFORE INSERT ON "+table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
		p.check(t, "PATCH", adminPath+"products/1", `{"images":[],"reason":"rollback"}`, 503)
		p.exec(t, "DROP TRIGGER reject_product")
		p.assertSQL(t, 2, "SELECT COUNT(*) FROM product_spu_image")
		p.assertSQL(t, 4, "SELECT cache_version FROM product_spu WHERE id=1")
		p.assertSQL(t, 0, "SELECT COUNT(*) FROM outbox_events WHERE payload->>'$.reason'='rollback'")
	}
	p.check(t, "POST", adminPath+"products/1/unpublish", why, 200)
	p.check(t, "GET", publicPath+"products/1", "", 404)
}
func TestProductConcurrent(t *testing.T) {
	p := catalogTest(t)
	p.seed(t)
	pair := func(a, b [3]string, x, y int) {
		t.Helper()
		r := p.race(t, a, b)
		if !(r[0] == x && r[1] == y || r[1] == x && r[0] == y) {
			t.Fatal(r)
		}
	}
	cat := func(code, parent string) [3]string {
		return [3]string{"POST", "categories", fmt.Sprintf(`{"category_code":"%s","parent_id":%s,"name":"node","reason":"create"}`, code, parent)}
	}
	for _, v := range [][3]string{cat("X", "null"), {"POST", "products/1/skus", strings.Replace(skuBody, `"B"`, `"X"`, 1)}} {
		pair(v, v, 201, 409)
	}
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM product_sku WHERE sku_code='X'")
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM product_category WHERE category_code='X'")
	move := func(id, to string) [3]string {
		return [3]string{"PATCH", "categories/" + id, `{"parent_id":"` + to + `","reason":"move"}`}
	}
	pair(move("1", "2"), move("2", "1"), 200, 409)
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM product_category WHERE level=2")
	p.check(t, "PATCH", adminPath+"categories/1", `{"parent_id":null,"reason":"reset"}`, 200)
	p.check(t, "PATCH", adminPath+"categories/2", `{"parent_id":"1","reason":"reset"}`, 200)
	v := cat("Y", "null")
	p.check(t, v[0], adminPath+v[1], v[2], 201)
	var y string
	if e := p.db.Get(&y, "SELECT id FROM product_category WHERE category_code='Y'"); e != nil {
		t.Fatal(e)
	}
	r := p.race(t, move("1", y), cat("Z", `"2"`))
	if !(r[0] == 200 && r[1] == 409 || r[0] == 409 && r[1] == 201) {
		t.Fatal(r)
	}
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM product_category c JOIN product_category a ON c.parent_id=a.id WHERE c.level<>a.level+1 OR c.level>3")
	image := func(k string) [3]string {
		return [3]string{"PATCH", "products/1", fmt.Sprintf(`{"images":["https://%s/1","https://%s/2"],"reason":"replace"}`, k, k)}
	}
	pair(image("a"), image("b"), 200, 200)
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM product_spu p JOIN product_spu_image i ON i.spu_id=p.id AND i.position=1 JOIN product_spu_image j ON j.spu_id=p.id AND j.position=2 WHERE p.main_image=i.url AND j.url=REPLACE(i.url,'/1','/2')")
	pair([3]string{"PATCH", "skus/1", `{"sale_price":150,"reason":"price"}`}, [3]string{"PATCH", "skus/1", `{"sale_price":200,"reason":"price"}`}, 200, 200)
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM product_sku WHERE id=1 AND sale_price IN(150,200)")
	up, down := [3]string{"POST", "products/1/publish", why}, [3]string{"POST", "products/1/unpublish", why}
	pair(up, down, 200, 200)
	p.check(t, "POST", adminPath+down[1], why, 200)
	p.check(t, "PATCH", adminPath+"skus/2", `{"status":"DISABLED","reason":"hide"}`, 200)
	r = p.race(t, up, [3]string{"PATCH", "skus/1", `{"status":"DISABLED","reason":"hide"}`})
	if r[1] != 200 || r[0] != 200 && r[0] != 409 {
		t.Fatal(r)
	}
	p.check(t, "GET", publicPath+"products/1", "", 404)
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM product_sku WHERE status='ENABLED'")
}
func TestProductFiltersAndConstraints(t *testing.T) {
	p := catalogTest(t)
	p.seed(t)
	u, e := user.New(context.Background(), p.db.DB, []byte(strings.Repeat("m", 32)), p.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	f := userFixture{service: u}
	f.register(t, "product_buyer")
	token := f.login(t, "product_buyer").AccessToken
	if p.call(token, "GET", adminPath+"products", "").Code != 401 {
		t.Fatal("user accepted")
	}
	for _, s := range []string{"0", "1.5", "-1", "18446744073709551616", "null"} {
		p.check(t, "PATCH", adminPath+"skus/1", `{"sale_price":`+s+`,"reason":"bad"}`, 400)
	}
	for _, q := range []string{"UPDATE product_sku SET sale_price=0", "UPDATE product_sku SET currency_code='cny'", "UPDATE product_spu_image SET position=10", "INSERT INTO product_spu_image(spu_id,position,url) VALUES(1,0,'x')", "INSERT INTO product_spu_image(spu_id,position,url) VALUES(1,1,'x')", "INSERT INTO product_spu_image(spu_id,position,url) VALUES(99,1,'x')", "INSERT INTO product_sku(spu_id,sku_no,sku_code,sku_name,sale_price,market_price) VALUES(1,'test','test','test',0,0)"} {
		if _, e := p.db.Exec(q); e == nil {
			t.Fatal(q)
		}
	}
	for i := 2; i <= 3; i++ {
		p.check(t, "POST", adminPath+"products", strings.Replace(spuBody, "tea", fmt.Sprintf("tea%d", i), 1), 201)
		if i == 2 {
			p.check(t, "POST", adminPath+"products/2/skus", strings.Replace(strings.Replace(skuBody, `"B"`, `"C"`, 1), "100", "200", 1), 201)
			p.check(t, "POST", adminPath+"products/2/publish", why, 200)
		}
	}
	p.check(t, "POST", adminPath+"products/1/skus", strings.Replace(strings.Replace(skuBody, `"B"`, `"D"`, 1), "100", "300", 1), 201)
	for path, want := range map[string]string{publicPath + "products?page_size=1&sort=price_desc": `"product_id":"2"`, publicPath + "products?page_size=1&sort=price_asc": `"product_id":"1"`, publicPath + "products?keyword=tea&category_id=1": `"total":2`, publicPath + "products?keyword=%25": `"total":0`, publicPath + "products?category_id=2": `"total":0`, adminPath + "products?page=3&page_size=1&sort=price_desc": `"product_id":"3"`, adminPath + "products?status=DRAFT": `"total":1`} {
		if !strings.Contains(p.check(t, "GET", path, "", 200), want) {
			t.Fatal(path, want)
		}
	}
}
