package inventoryhttp

import (
	"strings"
	"testing"
)

func TestStrictAdjustment(t *testing.T) {
	const raw = `{"adjustment_no":"A","reason":"盘点","items":[{"warehouse_code":"DEFAULT","sku_id":"1","delta":-1}]}`
	if _, e := decode(strings.NewReader(raw)); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{raw + raw, strings.Replace(raw, "-1", "1.1", 1), strings.Replace(raw, "-1", "9223372036854775808", 1), strings.Replace(raw, "-1", "1,\"delta\":2", 1), strings.Replace(raw, "\"1\"", "1", 1), strings.Replace(raw, "\"1\"", "\"01\"", 1), strings.Replace(raw, "reason", "Reason", 1), strings.Replace(raw, "reason", "operator_id", 1)} {
		if _, e := decode(strings.NewReader(s)); e == nil {
			t.Fatal(s)
		}
	}
	for _, q := range []string{"page=1&page=2", "sku_id=x", "warehouse_code=X", "page=0", "x=y", "order_no=1"} {
		if _, e := filter(q, true); e == nil {
			t.Fatal(q)
		}
	}
}
