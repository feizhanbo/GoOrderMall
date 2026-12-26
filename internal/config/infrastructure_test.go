package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInfrastructureConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("mysql:\n  enabled: true\n  database: test\n  user: tester\n  max_open: 5\nredis:\n  enabled: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"ORDERSYS_MYSQL_MAX_OPEN": "8", "ORDERSYS_MYSQL_PASSWORD": "secret", "ORDERSYS_DEPENDENCY_TIMEOUT": "1s"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	c, err := load(path, "api", lookup)
	if err != nil {
		t.Fatal(err)
	}
	if c.MySQL.MaxOpen != 8 || c.MySQL.Password != "secret" || c.DependencyTimeout != time.Second || c.Redis.PoolSize != 10 {
		t.Fatal("defaults or overrides incorrect")
	}
	for key, value := range map[string]string{"ORDERSYS_MYSQL_MAX_OPEN": "0", "ORDERSYS_REDIS_DB": "-1", "ORDERSYS_REDIS_ENABLED": "secret", "ORDERSYS_DEPENDENCY_TIMEOUT": "secret", "ORDERSYS_MYSQL_USER": ""} {
		saved, exists := env[key]
		env[key] = value
		_, err = load(path, "api", lookup)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid config accepted or leaked: %s %v", key, err)
		}
		if exists {
			env[key] = saved
		} else {
			delete(env, key)
		}
	}
}

func TestInvalidYAMLDoesNotLeakPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(path, []byte("mysql:\n  password: [private-secret]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := load(path, "api", func(string) (string, bool) { return "", false })
	if err == nil || strings.Contains(err.Error(), "private-secret") {
		t.Fatal("sensitive YAML error", err)
	}
}
