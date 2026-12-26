package producthttp

import (
	"strings"
	"testing"
)

func TestStrictProductInput(t *testing.T) {
	for _, s := range []string{`{}`, `{"reason":"x"}`, `{"reason":"x","name":null}`, `{"reason":"x","name":"a","name":"b"}`, `{"reason":"x","status":"DRAFT"}`, `{"reason":"x","category_id":"01"}`, `{"reason":"x","category_id":"18446744073709551616"}`, `{"reason":"x","images":[]} {}`} {
		if _, _, e := body(strings.NewReader(s), "product.update"); e == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"page=0", "status=DRAFT", "page_size=101", "sort=price", "category_id=-1", "page=2&page=1", "keyword="} {
		if _, e := filter(s, "products", false); e == nil {
			t.Fatal(s)
		}
	}
}
