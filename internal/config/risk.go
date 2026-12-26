package config

import (
	"fmt"
	"net/netip"
)

// Risk config does not activate routes; authentication composition must require the key.
type Risk struct {
	HashKey string `yaml:"hash_key"`
}

func (c Config) validateRisk() error {
	if c.Risk.HashKey != "" && len(c.Risk.HashKey) < 32 {
		return fmt.Errorf("risk.hash_key requires at least 32 bytes")
	}
	for _, v := range c.HTTP.TrustedProxies {
		p, e := netip.ParsePrefix(v)
		if e != nil || p.Addr().Is4In6() {
			return fmt.Errorf("invalid trusted proxy CIDR")
		}
	}
	return nil
}
