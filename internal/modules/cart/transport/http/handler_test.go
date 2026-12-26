package carthttp

import (
	"strings"
	"testing"
)

func TestDecode(t *testing.T) {
	for _, body := range []string{`{}`, `{"quantity":null}`, `{"quantity":1,"quantity":2}`, `{"selected":null}`, `{"selected":0}`, `{"selected":true} []`, `{"user_id":"1","selected":true}`, `{"quantity":0}`, `{"quantity":1.2}`, `{"quantity":18446744073709551616}`, `{"quantity":1000}`, `{"sku_id":"1","quantity":2}`} {
		if _, e := decode(strings.NewReader(body), false); e == nil {
			t.Fatal(body)
		}
	}
	for _, body := range []string{`{"sku_id":"1"}`, `{"sku_id":1,"quantity":1}`, `{"sku_id":"01","quantity":1}`, `{"sku_id":"18446744073709551616","quantity":1}`, `{"sku_id":"1","quantity":2,"selected":false}`} {
		if _, e := decode(strings.NewReader(body), true); e == nil {
			t.Fatal(body)
		}
	}
	v, e := decode(strings.NewReader(`{"selected":false}`), false)
	if e != nil || v.q != nil || v.selected == nil || *v.selected {
		t.Fatal(v, e)
	}
}
