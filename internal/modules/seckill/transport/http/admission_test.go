package seckillhttp

import "testing"

func TestStrictSubmit(t *testing.T) {
	const valid = `{"sku_id":"1","quantity":999,"address_id":"2","session_version":"3"}`
	if _, err := parseSubmit([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{valid + "{}", valid[:len(valid)-1] + `,"quantity":1}`, valid[:len(valid)-1] + `,"user_id":"1"}`,
		`{"sku_id":"01","quantity":1,"address_id":"2","session_version":"3"}`,
		`{"sku_id":"1","quantity":1000,"address_id":"2","session_version":"3"}`,
		`{"sku_id":"1","quantity":0,"address_id":"2","session_version":"3"}`,
		`{"sku_id":"1","quantity":1,"address_id":"2","session_version":3}`} {
		if _, e := parseSubmit([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}
