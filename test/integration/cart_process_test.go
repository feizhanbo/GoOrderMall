//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"ordersys/internal/modules/admin"
	ad "ordersys/internal/modules/admin/api"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const cartPath = "/api/v1/cart"
const itemsPath = cartPath + "/items"

type cartWire struct {
	ID        string  `json:"item_id"`
	SKU       string  `json:"sku_id"`
	Quantity  int     `json:"quantity"`
	Selected  bool    `json:"selected"`
	Available bool    `json:"available"`
	Reason    *string `json:"unavailable_reason"`
	Product   *struct {
		Images []string `json:"images"`
	} `json:"product"`
	Variant *struct {
		Price uint64 `json:"sale_price"`
	} `json:"sku"`
}
type cartData struct {
	cartWire
	Items     []cartWire `json:"items"`
	Access    string     `json:"access_token"`
	Address   string     `json:"address_id"`
	ProductID string     `json:"product_id"`
}

func startCartAPI(t *testing.T, ctx context.Context, bin string, env []string) (string, func()) {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := ln.Addr().String()
	if e = ln.Close(); e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, bin)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "ORDERSYS_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Env = append(cmd.Env, "ORDERSYS_HTTP_ADDR="+addr)
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = cmd.Wait() }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			select {
			case <-done:
				t.Error("API exited unexpectedly")
			default:
				if e := cmd.Process.Kill(); e != nil {
					t.Error(e)
				}
				<-done
			}
		})
	}
	t.Cleanup(stop)
	base := "http://" + addr
	client := http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			t.Fatal("API exited before readiness")
		default:
		}
		r, e := client.Get(base + "/ready")
		if e == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				t.Log("API ready, pid", cmd.Process.Pid)
				return base, stop
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Fatal("API readiness deadline")
	return "", nil
}
func TestCartProcessRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	bin := filepath.Join(t.TempDir(), "cart-api.exe")
	build := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", bin, "../../cmd/api")
	if output, e := build.CombinedOutput(); e != nil {
		t.Fatal(e, string(output))
	}
	f := newRisk(t)
	var name string
	if e := f.db.Get(&name, "SELECT DATABASE()"); e != nil || !strings.HasPrefix(name, "ordersys_fnd003_") {
		t.Fatal("expected isolated database")
	}
	// A random SPU ID isolates cache invalidation keys from other runs.
	start, _ := strconv.ParseUint(runID(t)[:12], 16, 64)
	if _, e := f.db.Exec(fmt.Sprintf("ALTER TABLE product_spu AUTO_INCREMENT=%d", start+1)); e != nil {
		t.Fatal(e)
	}
	adminKey := runID(t) + runID(t)
	a, e := admin.New(ctx, f.db.DB, []byte(adminKey), f.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	root := ad.Credentials{Account: "cart_admin", Password: "strong-password-123"}
	if _, e = a.Manage(ctx, "", ad.Change{Operation: "bootstrap", Credentials: root}); e != nil {
		t.Fatal(e)
	}
	c := configuration(t)
	env := []string{"ORDERSYS_ENV=test", "ORDERSYS_MYSQL_ENABLED=true", "ORDERSYS_MYSQL_DATABASE=" + name, "ORDERSYS_MYSQL_ADDR=" + c.MySQL.Addr, "ORDERSYS_MYSQL_USER=" + c.MySQL.User, "ORDERSYS_MYSQL_PASSWORD=" + c.MySQL.Password,
		"ORDERSYS_REDIS_ENABLED=true", "ORDERSYS_REDIS_ADDR=" + c.Redis.Addr, "ORDERSYS_REDIS_DB=" + strconv.Itoa(c.Redis.DB), "ORDERSYS_REDIS_PASSWORD=" + c.Redis.Password,
		"ORDERSYS_AUTH_ENABLED=true", "ORDERSYS_ADMIN_ENABLED=true", "ORDERSYS_PRODUCT_ENABLED=true", "ORDERSYS_CART_ENABLED=true", "ORDERSYS_AUTH_SIGNING_KEY=" + runID(t) + runID(t), "ORDERSYS_ADMIN_SIGNING_KEY=" + adminKey, "ORDERSYS_RISK_HASH_KEY=" + runID(t) + runID(t)}
	base, stop := startCartAPI(t, ctx, bin, env)
	client := http.Client{Timeout: 12 * time.Second}
	defer client.CloseIdleConnections()
	fixtures := map[string]json.RawMessage{}
	call := func(method, path, token, body string, status int) cartData {
		t.Helper()
		req, e := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, e := io.ReadAll(res.Body)
		if e != nil {
			t.Fatal(e)
		}
		var v struct {
			Data cartData `json:"data"`
			Code string   `json:"code"`
		}
		if json.Unmarshal(raw, &v) != nil || res.StatusCode != status {
			t.Fatalf("%s %s got %d %s want %d", method, path, res.StatusCode, v.Code, status)
		}
		if strings.HasPrefix(path, cartPath) {
			route := strings.Split(path, "?")[0]
			if strings.HasPrefix(route, itemsPath+"/") {
				route = itemsPath + "/{item_id}"
			}
			fixtures[fmt.Sprintf("%s %s %d %d", method, route, status, len(fixtures))] = raw
			if status == 404 && v.Code != "RESOURCE_NOT_FOUND" || status == 400 && v.Code != "VALIDATION_ERROR" || status == 401 && v.Code != "UNAUTHORIZED" || status == 503 && v.Code != "SYSTEM_BUSY" {
				t.Fatal("unexpected cart code", v.Code)
			}
			if status == 409 {
				want := "PRODUCT_UNAVAILABLE"
				if strings.Contains(body, "999") {
					want = "CART_LIMIT_EXCEEDED"
				}
				if v.Code != want {
					t.Fatal(v.Code, want)
				}
			}
		}
		return v.Data
	}
	login := func(prefix, creds string) string {
		t.Helper()
		token := call("POST", prefix+"auth/login", "", creds, 200).Access
		if token == "" {
			t.Fatal("no access token")
		}
		return token
	}
	userA := `{"account":"cart_buyer","password":"PrivatePassword123"}`
	userB := `{"account":"cart_other","password":"PrivatePassword123"}`
	adminBody := string(mustJSON(t, root))
	operator := login(adminPath, adminBody)
	call("POST", adminPath+"categories", operator, catBody, 201)
	pid := call("POST", adminPath+"products", operator, spuBody, 201).ProductID
	prod := adminPath + "products/" + pid
	call("POST", prod+"/skus", operator, skuBody, 201)
	call("POST", prod+"/publish", operator, why, 200)
	call("GET", publicPath+"products", "", "", 200)
	call("POST", publicPath+"auth/register", "", userA, 201)
	buyer := login(publicPath, userA)
	addr := call("POST", addresses, buyer, addressBody, 201).Address
	if addr == "" {
		t.Fatal("address missing")
	}
	if items := call("GET", cartPath, buyer, "", 200).Items; items == nil || len(items) != 0 {
		t.Fatal("expected empty cart")
	}
	add := `{"sku_id":"1","quantity":2}`
	item := call("POST", itemsPath, buyer, add, 200)
	if item.ID == "" || !item.Selected || item.Quantity != 2 || item.Product == nil || len(item.Product.Images) != 2 {
		t.Fatal("new line")
	}
	path := itemsPath + "/" + item.ID
	for _, op := range [][2]string{{"GET", cartPath}, {"POST", itemsPath}, {"PATCH", path}, {"DELETE", path}} {
		for _, token := range []string{"", operator} {
			call(op[0], op[1], token, "", 401)
		}
	}
	call("GET", cartPath+"?user_id=2", buyer, "", 400)
	call("POST", itemsPath, buyer, `{"sku_id":"1","quantity":0}`, 400)
	call("PATCH", path, buyer, "{}", 400)
	call("DELETE", itemsPath+"/01", buyer, "", 400)
	call("PATCH", path, buyer, `{"quantity":3,"selected":false}`, 200)
	item = call("POST", itemsPath, buyer, add, 200)
	if item.Selected || item.Quantity != 5 {
		t.Fatal("merge changed selection")
	}
	call("POST", itemsPath, buyer, `{"sku_id":"1","quantity":999}`, 409)
	stop()
	base, _ = startCartAPI(t, ctx, bin, env)
	buyer = login(publicPath, userA)
	operator = login(adminPath, adminBody)
	call("GET", addresses+"/"+addr, buyer, "", 200)
	read := func() cartWire {
		t.Helper()
		items := call("GET", cartPath, buyer, "", 200).Items
		if len(items) != 1 {
			t.Fatal(len(items))
		}
		return items[0]
	}
	v := read()
	if v.ID != item.ID || v.SKU != "1" || v.Quantity != 5 || v.Selected || !v.Available || v.Variant == nil || v.Variant.Price != 100 {
		t.Fatal("cart not restored")
	}
	call("POST", publicPath+"auth/register", "", userB, 201)
	other := login(publicPath, userB)
	if len(call("GET", cartPath, other, "", 200).Items) != 0 {
		t.Fatal("foreign cart")
	}
	call("GET", addresses+"/"+addr, other, "", 404)
	call("PATCH", path, other, `{"quantity":1}`, 404)
	call("DELETE", path, other, "", 200)
	call("PATCH", adminPath+"skus/1", buyer, `{"sale_price":123,"reason":"price"}`, 401)
	call("PATCH", adminPath+"skus/1", operator, `{"sale_price":123,"reason":"price"}`, 200)
	if v = read(); v.Variant == nil || v.Variant.Price != 123 || v.Quantity != 5 {
		t.Fatal("stale price or foreign mutation")
	}
	call("POST", prod+"/unpublish", operator, why, 200)
	call("POST", itemsPath, buyer, add, 409)
	call("PATCH", path, buyer, `{"quantity":2,"selected":true}`, 409)
	if v = read(); v.Selected || v.Available || v.Reason == nil || *v.Reason != "PRODUCT_UNAVAILABLE" || v.Quantity != 5 || v.Product == nil {
		t.Fatal("offline behavior")
	}
	for i := 0; i < 2; i++ {
		if !call("PATCH", path, buyer, `{"selected":true}`, 200).Selected {
			t.Fatal("cannot select")
		}
	}
	if _, e = f.db.Exec("UPDATE product_sku SET deleted_at=UTC_TIMESTAMP(3) WHERE id=1"); e != nil {
		t.Fatal(e)
	}
	if v = read(); v.Available || v.Product != nil || v.Variant != nil {
		t.Fatal("missing product")
	}
	if _, e = f.db.Exec("DROP TABLE product_sku"); e != nil {
		t.Fatal(e)
	}
	call("GET", cartPath, buyer, "", 503)
	for i := 0; i < 2; i++ {
		call("DELETE", path, buyer, "", 200)
	}
	if len(call("GET", cartPath, buyer, "", 200).Items) != 0 {
		t.Fatal("not deleted")
	}
	if filename := os.Getenv("ORDERSYS_CART_FIXTURES"); filename != "" {
		if e = os.WriteFile(filename, mustJSON(t, fixtures), 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Log("cart HTTP fixtures", len(fixtures))
}
