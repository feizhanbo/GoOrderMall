package config

import "testing"

func TestRiskConfiguration(t *testing.T) {
	c := Config{}
	if c.validateRisk() != nil {
		t.Fatal("unwired risk must not activate routes")
	}
	c.Risk.HashKey = "short"
	if c.validateRisk() == nil {
		t.Fatal("short key accepted")
	}
	c.Risk.HashKey = "01234567890123456789012345678901"
	c.HTTP.TrustedProxies = []string{"bad"}
	if c.validateRisk() == nil {
		t.Fatal("invalid CIDR accepted")
	}
	c.HTTP.TrustedProxies = []string{"127.0.0.0/8"}
	if c.validateRisk() != nil {
		t.Fatal("valid config rejected")
	}
	c2, e := load("", "api", func(k string) (string, bool) {
		if k == "ORDERSYS_RISK_HASH_KEY" {
			return c.Risk.HashKey, true
		}
		return "", false
	})
	if e != nil || c2.Risk.HashKey != c.Risk.HashKey {
		t.Fatal("risk env not loaded", e)
	}
	proxy, e := load("", "api", func(k string) (string, bool) {
		if k == "ORDERSYS_HTTP_TRUSTED_PROXIES" {
			return "127.0.0.0/8, ::1/128", true
		}
		return "", false
	})
	if e != nil || len(proxy.HTTP.TrustedProxies) != 2 {
		t.Fatal("proxy env not loaded", e)
	}
}
