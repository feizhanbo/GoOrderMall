//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"ordersys/internal/modules/cart/api"
	"ordersys/internal/modules/cart/application"
	"ordersys/internal/modules/cart/domain"
	product "ordersys/internal/modules/product/application"
	db "ordersys/internal/modules/product/infrastructure"
	"sync"
	"testing"
	"time"
)

func cartStore(t *testing.T) (*catalog, *application.Service) {
	t.Helper()
	f := newRisk(t)
	ctx := context.Background()
	p := &catalog{riskFixture: f}
	svc, e := product.New(ctx, f.db.DB, 10*time.Second, db.Cache{Client: f.r, Prefix: f.prefix, Warn: func(string, uint64) {}})
	if e != nil {
		t.Fatal(e)
	}
	p.service = svc
	cart, e := application.New(ctx, f.db.DB, svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	p.exec(t, "INSERT INTO product_category(category_code,category_name,level) VALUES('C','cat',1)")
	p.exec(t, "INSERT INTO product_spu(spu_no,category_id,product_name,status) VALUES('P',1,'demo','ON_SALE')")
	p.exec(t, "INSERT INTO product_spu_image(spu_id,position,url) VALUES(1,2,'https://example.test/2'),(1,1,'https://example.test/1')")
	p.exec(t, `INSERT INTO product_sku(spu_id,sku_no,sku_code,sku_name,sale_price,market_price)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<201)
 SELECT 1,CONCAT('N',n),CONCAT('C',n),'variant',n,0 FROM seq ORDER BY n`)
	return p, cart
}
func cartRace(n int, run func(int) error) []error {
	ready := make(chan struct{})
	var wg sync.WaitGroup
	out := make([]error, n)
	for i := range out {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-ready; out[i] = run(i) }(i)
	}
	close(ready)
	wg.Wait()
	return out
}
func TestCartConcurrent(t *testing.T) {
	p, s := cartStore(t)
	ctx := context.Background()
	for _, e := range cartRace(8, func(i int) error { _, e := s.Add(ctx, 1, 1, 1); return e }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM cart_main")
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM cart_item WHERE quantity=8 AND selected=1")
	q, b := 998, false
	if _, e := s.Patch(ctx, 1, 1, &q, &b); e != nil {
		t.Fatal(e)
	}
	race := func(a, b int) {
		errs := cartRace(2, func(i int) error { _, e := s.Add(ctx, 1, uint64(a+i*b), 1); return e })
		if !(errs[0] == nil && errs[1] == domain.ErrLimit || errs[1] == nil && errs[0] == domain.ErrLimit) {
			t.Fatal(errs)
		}
	}
	race(1, 0)
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM cart_item WHERE quantity=999 AND selected=0")
	p.exec(t, "INSERT INTO cart_item(cart_id,sku_id,quantity) SELECT 1,id,1 FROM product_sku WHERE id BETWEEN 2 AND 199")
	race(200, 1)
	if _, e := s.Add(ctx, 1, 2, 1); e != nil {
		t.Fatal(e)
	}
	list, e := s.List(ctx, 1)
	if e != nil || len(list) != 200 || list[1].Item.Quantity != 2 {
		t.Fatal(len(list), e)
	}
	for _, l := range list {
		if !l.View.Available || l.View.SKUID != l.Item.SKUID || l.View.SalePrice != l.Item.SKUID || len(l.View.Images) != 2 || l.View.Images[0] != "https://example.test/1" {
			t.Fatal(l)
		}
	}
	for _, e := range cartRace(2, func(i int) error {
		if i == 0 {
			return s.Delete(ctx, 1, 1)
		}
		_, e := s.Patch(ctx, 1, 1, nil, &b)
		if errors.Is(e, api.ErrMissing) {
			return nil
		}
		return e
	}) {
		if e != nil {
			t.Fatal(e)
		}
	}
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM cart_item WHERE id=1")
	p.assertSQL(t, 199, "SELECT COUNT(*) FROM cart_item")
	for _, e := range cartRace(8, func(i int) error { _, e := s.Add(ctx, uint64(100+i), 1, 1); return e }) {
		if e != nil {
			t.Fatal(e)
		}
	}
	p.assertSQL(t, 8, "SELECT COUNT(*) FROM cart_item i JOIN cart_main c ON i.cart_id=c.id WHERE c.user_id>=100 AND i.quantity=1 AND i.sku_id=1")

}
func TestCartOwnershipSelectionAndRollback(t *testing.T) {
	p, s := cartStore(t)
	ctx := context.Background()
	list, e := s.List(ctx, 1)
	if e != nil || len(list) != 0 {
		t.Fatal(e)
	}
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM cart_main")
	p.exec(t, "CREATE TRIGGER reject_cart AFTER INSERT ON cart_item FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rollback'")
	if _, e = s.Add(ctx, 1, 1, 1); e == nil {
		t.Fatal("write failure ignored")
	}
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM cart_main")
	p.assertSQL(t, 0, "SELECT COUNT(*) FROM cart_item")
	p.exec(t, "DROP TRIGGER reject_cart")
	var ids []uint64
	for _, uid := range []uint64{1, 1, 1, 2} {
		l, e := s.Add(ctx, uid, uint64(len(ids)+1), len(ids)+1)
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, l.Item.ID)
	}
	no := false
	if _, e = s.Patch(ctx, 1, ids[1], nil, &no); e != nil {
		t.Fatal(e)
	}
	for _, arg := range [][]uint64{nil, {}, {0}, {ids[0], ids[0]}} {
		if out, e := s.GetSelection(ctx, 1, arg); e != api.ErrInvalid || out != nil {
			t.Fatal(out, e)
		}
	}
	for _, id := range []uint64{ids[3], 999} {
		if out, e := s.GetSelection(ctx, 1, []uint64{ids[0], id}); e != api.ErrMissing || out != nil {
			t.Fatal(out, e)
		}
		if _, e = s.Patch(ctx, 1, id, nil, &no); e != api.ErrMissing {
			t.Fatal(e)
		}
		if e = s.Delete(ctx, 1, id); e != nil {
			t.Fatal(e)
		}
	}
	p.assertSQL(t, 4, "SELECT COUNT(*) FROM cart_item")
	selected, e := s.GetSelection(ctx, 1, []uint64{ids[1], ids[0]})
	if e != nil || len(selected) != 2 || selected[0].Selected || selected[0].Quantity != 2 || !selected[1].Selected || selected[1].SKUID != 1 {
		t.Fatal(selected, e)
	}
	p.exec(t, "UPDATE product_sku SET deleted_at=UTC_TIMESTAMP(3) WHERE id=2")
	lines, e := s.List(ctx, 1)
	if e != nil || len(lines) != 3 || lines[1].View.SKUID != 0 || lines[1].View.Available {
		t.Fatal(e)
	}
	p.exec(t, "UPDATE product_category SET status='DISABLED'")
	q := 3
	if _, e = s.Patch(ctx, 1, ids[0], &q, &no); e != domain.ErrUnavailable {
		t.Fatal(e)
	}
	p.assertSQL(t, 1, "SELECT COUNT(*) FROM cart_item WHERE sku_id=1 AND quantity=1 AND selected=1")
	for _, bad := range []int{0, 1000} {
		for _, sql := range []string{"INSERT INTO cart_item(cart_id,sku_id,quantity) VALUES(1,6,%d)", "UPDATE cart_item SET quantity=%d WHERE sku_id=1"} {
			if _, e = p.db.Exec(fmt.Sprintf(sql, bad)); e == nil {
				t.Fatal("invalid quantity accepted", bad)
			}
		}
	}
	p.exec(t, "DROP TABLE product_sku")
	if _, e = s.List(ctx, 1); e == nil {
		t.Fatal("product failure hidden")
	}
	if e = s.Delete(ctx, 1, ids[0]); e != nil {
		t.Fatal(e)
	}
	if out, e := s.GetSelection(ctx, 1, ids[:2]); out != nil || e != api.ErrMissing {
		t.Fatal(out, e)
	}
	p.exec(t, "DROP TABLE cart_item")
	if _, e = application.New(ctx, p.db.DB, p.service, time.Second); e == nil {
		t.Fatal("startup accepted missing schema")
	}
}
