package config

import (
	"strings"
	"testing"
)

func TestCartDependencies(t *testing.T) {
	lookup := func(k string) (string, bool) { return "", false }
	cfg, e := load("", "api", lookup)
	if e != nil || cfg.Cart.Enabled {
		t.Fatal("cart must be opt-in", e)
	}
	env := map[string]string{"ORDERSYS_CART_ENABLED": "true", "ORDERSYS_MYSQL_ENABLED": "true", "ORDERSYS_MYSQL_DATABASE": "test", "ORDERSYS_MYSQL_USER": "tester", "ORDERSYS_REDIS_ENABLED": "true", "ORDERSYS_AUTH_SIGNING_KEY": strings.Repeat("a", 32), "ORDERSYS_RISK_HASH_KEY": strings.Repeat("b", 32)}
	lookup = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for _, key := range []string{"ORDERSYS_AUTH_ENABLED", "ORDERSYS_PRODUCT_ENABLED"} {
		if _, e = load("", "api", lookup); e == nil {
			t.Fatal("missing dependency", key)
		}
		env[key] = "true"
	}
	if cfg, e = load("", "api", lookup); e != nil || !cfg.Cart.Enabled {
		t.Fatal(e)
	}
}
