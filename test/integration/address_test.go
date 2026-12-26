//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	adminjwt "ordersys/internal/modules/admin/infrastructure"
	"ordersys/internal/modules/user"
	"ordersys/internal/modules/user/api"
)

const addresses = "/api/v1/users/me/addresses"
const addressBody = `{"recipient_name":"张三","phone":"000123","province":"浙江","city":"杭州","district":"西湖","detail":"测试街1号","postal_code":"001200","is_default":false}`

func addressOwner(t *testing.T, f *userFixture, name string) (string, api.Identity) {
	t.Helper()
	f.register(t, name)
	token := f.login(t, name).AccessToken
	id, e := f.service.ResolveSession(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	return token, id
}
func TestAddressHTTPAndSnapshot(t *testing.T) {
	ctx := context.Background()
	f := newUser(t)
	token, id := addressOwner(t, f, "address_a")
	other, otherID := addressOwner(t, f, "address_b")
	fixtures := map[string]json.RawMessage{}
	call := func(name, method, path, body, access string, status int) api.Address {
		t.Helper()
		w := f.request(method, addresses+path, body, access)
		if w.Code != status {
			t.Fatal(name, method, path, w.Code, "want", status)
		}
		if name != "" {
			fixtures[name] = append([]byte(nil), w.Body.Bytes()...)
		}
		var a api.Address
		if status < 300 && method != "DELETE" && (method != "GET" || path != "") {
			data(t, w, &a)
		}
		return a
	}
	call("Unauthorized", "GET", "", "", "", 401)
	codec, e := adminjwt.NewTokens(f.key)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	adminToken, e := codec.Sign(id.UserID, id.SessionID, now, now.Add(time.Minute), "admin")
	if e != nil {
		t.Fatal(e)
	}
	call("", "GET", "", "", adminToken, 401)
	call("Empty", "GET", "", "", token, 200)
	if !strings.Contains(string(fixtures["Empty"]), `"items":[]`) {
		t.Fatal("empty list")
	}
	a := call("Create", "POST", "", addressBody, token, 201)
	if !a.Default || a.ID == "" {
		t.Fatal("first must be default")
	}
	path := "/" + string(a.ID)
	key, e := strconv.ParseUint(string(a.ID), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := f.service.GetAddressSnapshot(ctx, id.UserID, key)
	if e != nil || snap.ID != a.ID || snap.RecipientName != "张三" || snap.Phone != "000123" || snap.Province != "浙江" || snap.City != "杭州" || snap.District != "西湖" || snap.Detail != "测试街1号" || snap.PostalCode == nil || *snap.PostalCode != "001200" {
		t.Fatal("incomplete snapshot", e)
	}
	if _, e = f.service.GetAddressSnapshot(ctx, otherID.UserID, key); code(e) != "RESOURCE_NOT_FOUND" {
		t.Fatal("snapshot ownership", e)
	}
	for _, tc := range []struct{ method, suffix, body string }{{"GET", "", ""}, {"PATCH", "", `{"detail":"changed"}`}, {"DELETE", "", ""}, {"PUT", "/default", ""}} {
		call("", tc.method, path+tc.suffix, tc.body, other, 404)
	}
	call("Detail", "GET", path, "", token, 200)
	for _, bad := range []string{"0", "01", "-2", "+3", "18446744073709551616"} {
		call("", "GET", "/"+bad, "", token, 400)
	}
	for _, body := range []string{`{}`, `{"user_id":"1"}`, `{"phone":null}`, `{"phone":123}`, `{"city":""}`, `{"postal_code":""}`, `{"is_default":null}`, `{"is_default":"true"}`, `{"city":"a","city":"b"}`, `{"detail":"` + strings.Repeat("字", 513) + `"}`} {
		call("Invalid", "PATCH", path, body, token, 400)
	}
	call("", "POST", "", `{"city":"a"}`, token, 400)
	for i := 0; i < 2; i++ {
		a = call("Patch", "PATCH", path, `{"detail":"新地址","is_default":false}`, token, 200)
		if a.Default || a.PostalCode == nil || a.Detail != "新地址" {
			t.Fatal("partial update")
		}
	}
	a = call("", "PATCH", path, `{"postal_code":null}`, token, 200)
	if a.PostalCode != nil {
		t.Fatal("postal clear")
	}
	b := call("", "POST", "", addressBody, token, 201)
	c := call("", "POST", "", addressBody, token, 201)
	if b.Default || c.Default {
		t.Fatal("unexpected default")
	}
	for i := 0; i < 2; i++ {
		if !call("Default", "PUT", path+"/default", "", token, 200).Default {
			t.Fatal("set default")
		}
	}
	call("List", "GET", "", "", token, 200)
	var list struct {
		Data api.AddressList `json:"data"`
	}
	if json.Unmarshal(fixtures["List"], &list) != nil || len(list.Data.Items) != 3 || list.Data.Items[0].ID != a.ID || list.Data.Items[1].ID != c.ID || list.Data.Items[2].ID != b.ID {
		t.Fatal("list order")
	}
	call("Delete", "DELETE", path, "", token, 200)
	call("Missing", "GET", path, "", token, 404)
	call("", "DELETE", path, "", token, 404)
	if _, e = f.service.GetAddressSnapshot(ctx, id.UserID, key); code(e) != "RESOURCE_NOT_FOUND" || snap.Detail != "测试街1号" || *snap.PostalCode != "001200" {
		t.Fatal("snapshot lifetime")
	}
	checkAddressCounts(t, f, id.UserID, 2, 0)
	for _, v := range []api.Address{b, c} {
		call("", "DELETE", "/"+string(v.ID), "", token, 200)
	}
	if !call("", "POST", "", addressBody, token, 201).Default {
		t.Fatal("new first")
	}
	if e = f.service.Logout(ctx, id); e != nil {
		t.Fatal(e)
	}
	call("", "GET", "", "", token, 401)
	if path := os.Getenv("ORDERSYS_ADDRESS_FIXTURES"); path != "" {
		raw, e := json.Marshal(fixtures)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func checkAddressCounts(t *testing.T, f *userFixture, uid uint64, total, defaults int) {
	t.Helper()
	var n, d int
	e := f.db.QueryRow("SELECT COALESCE(SUM(deleted_at IS NULL),0),COALESCE(SUM(is_default),0) FROM user_address WHERE user_id=?", uid).Scan(&n, &d)
	if e != nil || n != total || d != defaults {
		t.Fatalf("effective/default %d/%d expected %d/%d: %v", n, d, total, defaults, e)
	}
}
func together(n int, fn func(int) int) map[int]int {
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]int, n)
	for i := range results {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; results[i] = fn(i) }(i)
	}
	close(start)
	wg.Wait()
	counts := map[int]int{}
	for _, v := range results {
		counts[v]++
	}
	return counts
}
func TestAddressConcurrentQuotaAndDefault(t *testing.T) {
	f := newUser(t)
	token, id := addressOwner(t, f, "address_concurrent")
	create := func(i int) int { return f.request("POST", addresses, addressBody, token).Code }
	if r := together(4, create); r[201] != 4 {
		t.Fatal(r)
	}
	checkAddressCounts(t, f, id.UserID, 4, 1)
	if r := together(4, func(i int) int {
		return f.request("POST", addresses, strings.Replace(addressBody, "false", "true", 1), token).Code
	}); r[201] != 4 {
		t.Fatal(r)
	}
	checkAddressCounts(t, f, id.UserID, 8, 1)
	list, e := f.service.ListAddresses(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	put := func(i int) int {
		return f.request("PUT", fmt.Sprintf("%s/%s/default", addresses, list.Items[i].ID), "", token).Code
	}
	if r := together(8, put); r[200] != 8 {
		t.Fatal(r)
	}
	checkAddressCounts(t, f, id.UserID, 8, 1)
	for i := 8; i < 19; i++ {
		if create(i) != 201 {
			t.Fatal("create", i)
		}
	}
	if r := together(6, create); r[201] != 1 || r[409] != 5 {
		t.Fatal(r)
	}
	checkAddressCounts(t, f, id.UserID, 20, 1)
	w := f.request("POST", addresses, addressBody, token)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "ADDRESS_LIMIT_EXCEEDED") {
		t.Fatal("overflow response")
	}
	target := addresses + "/" + string(list.Items[0].ID)
	r := together(2, func(i int) int {
		if i == 0 {
			return f.request("DELETE", target, "", token).Code
		}
		return put(0)
	})
	if r[200] < 1 || r[200]+r[404] != 2 {
		t.Fatal(r)
	}
	if create(0) != 201 {
		t.Fatal("deleted quota not freed")
	}
	if put(1) != 200 {
		t.Fatal("reset default")
	}
	checkAddressCounts(t, f, id.UserID, 20, 1)
}
func TestAddressRollbackAndDisable(t *testing.T) {
	f := newUser(t)
	token, id := addressOwner(t, f, "address_failure")
	ctx := context.Background()
	var a, b api.Address
	data(t, f.request("POST", addresses, addressBody, token), &a)
	data(t, f.request("POST", addresses, addressBody, token), &b)
	if _, e := f.db.Exec("CREATE TRIGGER reject_default BEFORE UPDATE ON user_address FOR EACH ROW BEGIN IF NEW.is_default=1 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test'; END IF; END"); e != nil {
		t.Fatal(e)
	}
	w := f.request("PUT", addresses+"/"+string(b.ID)+"/default", "", token)
	if w.Code != 503 || strings.Contains(w.Body.String(), "测试街") {
		t.Fatal("failed switch", w.Code)
	}
	list, e := f.service.ListAddresses(ctx, id)
	if e != nil || len(list.Items) != 2 || list.Items[0].ID != a.ID || !list.Items[0].Default {
		t.Fatal("old default lost", e)
	}
	if _, e = f.db.Exec("DROP TRIGGER reject_default"); e != nil {
		t.Fatal(e)
	}
	key, e := strconv.ParseUint(string(a.ID), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e = f.service.DeleteAddress(cancelled, id, key); code(e) != "SYSTEM_BUSY" {
		t.Fatal("cancel", e)
	}
	checkAddressCounts(t, f, id.UserID, 2, 1)
	if _, e = f.db.Exec("RENAME TABLE user_address TO address_offline"); e != nil {
		t.Fatal(e)
	}
	if _, e = user.New(ctx, f.db.DB, f.key, f.svc, time.Second); code(e) != "SYSTEM_BUSY" {
		t.Fatal("missing migration", e)
	}
	if f.request("GET", addresses, "", token).Code != 503 {
		t.Fatal("missing table")
	}
	if _, e = f.db.Exec("RENAME TABLE address_offline TO user_address"); e != nil {
		t.Fatal(e)
	}
	r := together(2, func(i int) int {
		if i == 0 {
			if e := f.service.SetStatus(ctx, id.UserID, "DISABLED"); e != nil {
				return 500
			}
			return 200
		}
		return f.request("POST", addresses, addressBody, token).Code
	})
	if r[200] != 1 || r[401]+r[201] != 1 {
		t.Fatal(r)
	}
	checkAddressCounts(t, f, id.UserID, 2+r[201], 1)
	if f.request("GET", addresses, "", token).Code != 401 {
		t.Fatal("disabled")
	}
	if _, e = f.service.GetAddressSnapshot(ctx, id.UserID, key); code(e) != "UNAUTHORIZED" {
		t.Fatal("disabled snapshot", e)
	}
}
