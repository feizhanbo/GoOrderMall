package domain

import (
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	a, b, c := uint64(1), uint64(2), uint64(3)
	tree := map[uint64]Category{1: {Status: "ENABLED"}, 2: {Parent: &a, Status: "ENABLED"}, 3: {Parent: &b, Status: "ENABLED"}}
	if n, ok, e := Chain(tree, 3); n != 3 || !ok || e != nil {
		t.Fatal(n, e)
	}
	tree[1] = Category{Status: "DISABLED"}
	if _, ok, e := Chain(tree, 3); ok || e != nil {
		t.Fatal("disabled ancestor")
	}
	tree[4] = Category{Parent: &c}
	if _, _, e := Chain(tree, 4); e != State {
		t.Fatal(e)
	}
	tree[1] = Category{Parent: &b}
	if _, _, e := Chain(tree, 1); e != State {
		t.Fatal(e)
	}
	if _, _, e := Chain(tree, 5); e != Missing {
		t.Fatal(e)
	}
	if _, e := Transition("DRAFT", true, false); e != State {
		t.Fatal(e)
	}
	if v, e := Transition("ON_SALE", true, false); v != "ON_SALE" || e != nil {
		t.Fatal(v, e)
	}
	if v, e := Transition("ON_SALE", false, false); v != "DRAFT" || e != nil {
		t.Fatal(v, e)
	}
}
func TestFields(t *testing.T) {
	v := Variant{Sale: ^uint64(0), Currency: "CNY", Name: "s", Code: "code", Status: "ENABLED"}
	if !v.Valid() {
		t.Fatal("max price")
	}
	v.Sale = 0
	if v.Valid() {
		t.Fatal("free")
	}
	v.Sale = 1
	v.Currency = "USD"
	if v.Valid() {
		t.Fatal("currency")
	}
	p := Info{Name: strings.Repeat("茶", 255), Category: 1, Images: []string{}}
	for i := 0; i <= 9; i++ {
		if !p.Valid() {
			t.Fatal(i)
		}
		p.Images = append(p.Images, "https://example.test/a")
	}
	if p.Valid() {
		t.Fatal("image limit")
	}
	for _, s := range []string{"http://x", "https:///a", "https://:80", "https://a b"} {
		p.Images = []string{s}
		if p.Valid() {
			t.Fatal(s)
		}
	}
	p.Images = []string{}
	p.Name += "a"
	if p.Valid() {
		t.Fatal("name limit")
	}
	p.Name = "a"
	desc := strings.Repeat("茶", 22000)
	p.Description = &desc
	if p.Valid() {
		t.Fatal("text bytes")
	}
}
