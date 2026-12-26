package config

import (
	"strings"
	"testing"
)

func TestAuthConfiguration(t *testing.T) {
	c := Config{}
	if e := c.validateAuth("api"); e != nil {
		t.Fatal(e)
	}
	c.Auth.Enabled = true
	if c.validateAuth("api") == nil {
		t.Fatal("missing deps accepted")
	}
	if e := c.validateAuth("worker"); e != nil {
		t.Fatal("worker forced auth", e)
	}
	lookup := func(k string) (string, bool) {
		m := map[string]string{"ORDERSYS_AUTH_ENABLED": "true", "ORDERSYS_AUTH_SIGNING_KEY": strings.Repeat("a", 32), "ORDERSYS_AUTH_TIMEOUT": "5s", "ORDERSYS_RISK_HASH_KEY": strings.Repeat("r", 32), "ORDERSYS_MYSQL_ENABLED": "true", "ORDERSYS_MYSQL_DATABASE": "test", "ORDERSYS_MYSQL_USER": "test", "ORDERSYS_REDIS_ENABLED": "true"}
		v, ok := m[k]
		return v, ok
	}
	got, e := load("", "api", lookup)
	if e != nil || !got.Auth.Enabled {
		t.Fatal(e)
	}
	got.Auth.SigningKey = got.Risk.HashKey
	if got.validateAuth("api") == nil {
		t.Fatal("shared secrets accepted")
	}
}
