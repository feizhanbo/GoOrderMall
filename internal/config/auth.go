package config

import (
	"fmt"
	"time"
)

type Auth struct {
	Enabled    bool          `yaml:"enabled"`
	SigningKey string        `yaml:"signing_key"`
	Timeout    time.Duration `yaml:"timeout"`
}

func (c Config) validateAuth(service string) error {
	if service != "api" || !c.Auth.Enabled {
		return nil
	}
	if !c.MySQL.Enabled || !c.Redis.Enabled || len(c.Auth.SigningKey) < 32 || len(c.Risk.HashKey) < 32 || c.Auth.SigningKey == c.Risk.HashKey || c.Auth.Timeout <= 0 {
		return fmt.Errorf("enabled auth requires MySQL, Redis, distinct signing/risk keys (32+ bytes) and positive timeout")
	}
	return nil
}
