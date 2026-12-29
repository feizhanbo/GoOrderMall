package orderhttp

import (
	"strings"
	"testing"
)

func TestInvalidSubmit(t *testing.T) {
	const valid = `{"address_id":"1","quote_id":"q","order_type":"NORMAL","items":[{"sku_id":"3","quantity":1}]}`
	if _, e := decode(strings.NewReader(valid), true); e != nil {
		t.Fatal(e)
	}
	for _, x := range []string{`"items":[],`, `"cart_item_ids":[],`, `"remark":null,`, `"points_to_use":-1,`, `"coupon":"free",`, `"payable_amount":1,`, `"Order_type":"NORMAL",`} {
		if _, e := decode(strings.NewReader("{"+x+valid[1:]), true); e == nil {
			t.Fatal(x)
		}
	}
	for _, x := range []string{strings.Replace(valid, "NORMAL", "SECKILL", 1), strings.Replace(valid, `"3"`, `"03"`, 1), strings.Replace(valid, "quantity", "unit_price", 1), strings.Replace(valid, "]", `,{"sku_id":"3","quantity":2}]`, 1)} {
		if _, e := decode(strings.NewReader(x), true); e == nil {
			t.Fatal(x)
		}
	}
}
