package config

import (
	"strings"
	"testing"
)

func TestPaymentConfiguration(t *testing.T) {
	vars := map[string]string{"ORDERSYS_AUTH_SIGNING_KEY": strings.Repeat("a", 32), "ORDERSYS_ADMIN_SIGNING_KEY": strings.Repeat("m", 32), "ORDERSYS_RISK_HASH_KEY": strings.Repeat("r", 32), "ORDERSYS_MYSQL_DATABASE": "test", "ORDERSYS_MYSQL_USER": "test"}
	lookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	if c, e := load("", "api", lookup); e != nil || c.Payment.MockEnabled {
		t.Fatal(e)
	}
	for _, k := range []string{"MYSQL", "REDIS", "AUTH", "ADMIN", "CART", "PRODUCT", "INVENTORY", "ORDER", "PAYMENT_MOCK"} {
		vars["ORDERSYS_"+k+"_ENABLED"] = "true"
	}
	if _, err := load("", "api", lookup); err == nil {
		t.Fatal("missing callback configuration")
	}
	vars["ORDERSYS_PAYMENT_CALLBACK_KEY"] = strings.Repeat("k", 32)
	vars["ORDERSYS_PAYMENT_CALLBACK_URL"] = "http://127.0.0.1:8080"
	for _, env := range []string{"test", "local"} {
		vars["ORDERSYS_ENV"] = env
		if c, e := load("", "api", lookup); e != nil || !c.Payment.MockEnabled {
			t.Fatal(env, e)
		}
	}
	vars["ORDERSYS_ENV"] = "prod"
	for _, service := range []string{"api", "worker"} {
		if _, e := load("", service, lookup); e == nil || !strings.Contains(e.Error(), "mock payment") {
			t.Fatal(service, e)
		}
	}
}
