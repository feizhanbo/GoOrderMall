package seckillhttp

import (
	"ordersys/internal/modules/seckill/api"
	"testing"
)

func TestPublishInput(t *testing.T) {
	if _, err := decode([]byte(`{"version":"1","reason":"publish"}`), api.Publish); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"version":1,"reason":"test"}`,
		`{"version":"01","reason":"test"}`,
		`{"version":"18446744073709551616","reason":"test"}`,
		`{"version":"1","reason":"test","operator_id":"1"}`,
		`{"version":"1","version":"1","reason":"test"}`,
		`{"version":"1","reason":null}`,
		`{"version":"1","reason":"test"}{}`,
	} {
		if _, err := decode([]byte(body), api.Publish); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
