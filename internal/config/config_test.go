package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	for _, tt := range []struct {
		name, yaml, role string
		env              map[string]string
		wantErr          bool
	}{
		{name: "defaults", role: "api"},
		{name: "production admission", role: "api", env: map[string]string{"ORDERSYS_ENV": "prod", "ORDERSYS_SECKILL_ADMISSION": "true", "ORDERSYS_SECKILL_ENABLED": "true"}, wantErr: true},
		{name: "local admission", role: "worker", env: map[string]string{"ORDERSYS_SECKILL_ADMISSION": "true"}, wantErr: true},
		{name: "admission missing activity", role: "api", env: map[string]string{"ORDERSYS_ENV": "test", "ORDERSYS_SECKILL_ADMISSION": "true"}, wantErr: true},
		{name: "yaml and environment", role: "api", yaml: "env: test\nhttp:\n  addr: 127.0.0.1:9000\nlog:\n  level: debug\nshutdown_timeout: 2s\n", env: map[string]string{"ORDERSYS_HTTP_ADDR": "localhost:8081"}},
		{name: "unknown field", role: "api", yaml: "typo: value\n", wantErr: true},
		{name: "malformed YAML", role: "api", yaml: "env: [", wantErr: true},
		{name: "multiple documents", role: "api", yaml: "env: local\n---\nenv: prod\n", wantErr: true},
		{name: "empty env", role: "api", env: map[string]string{"ORDERSYS_ENV": ""}, wantErr: true},
		{name: "invalid environment", role: "api", env: map[string]string{"ORDERSYS_ENV": "production"}, wantErr: true},
		{name: "invalid level", role: "api", env: map[string]string{"ORDERSYS_LOG_LEVEL": "trace"}, wantErr: true},
		{name: "empty address", role: "api", env: map[string]string{"ORDERSYS_HTTP_ADDR": ""}, wantErr: true},
		{name: "bad address", role: "api", env: map[string]string{"ORDERSYS_HTTP_ADDR": "localhost"}, wantErr: true},
		{name: "missing host", role: "api", env: map[string]string{"ORDERSYS_HTTP_ADDR": ":8080"}, wantErr: true},
		{name: "zero port", role: "api", env: map[string]string{"ORDERSYS_HTTP_ADDR": "127.0.0.1:0"}, wantErr: true},
		{name: "port overflow", role: "api", env: map[string]string{"ORDERSYS_HTTP_ADDR": "127.0.0.1:65536"}, wantErr: true},
		{name: "empty timeout", role: "api", env: map[string]string{"ORDERSYS_SHUTDOWN_TIMEOUT": ""}, wantErr: true},
		{name: "zero timeout", role: "api", yaml: "shutdown_timeout: 0s", wantErr: true},
		{name: "negative timeout", role: "api", env: map[string]string{"ORDERSYS_SHUTDOWN_TIMEOUT": "-1s"}, wantErr: true},
		{name: "worker ignores HTTP", role: "worker", env: map[string]string{"ORDERSYS_HTTP_ADDR": ""}},
		{name: "unknown role", role: "other", wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.yaml != "" {
				path = filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, []byte(tt.yaml), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := load(path, tt.role, func(k string) (string, bool) { v, ok := tt.env[k]; return v, ok })
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load error = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.name == "defaults" && (c.Env != "local" || c.HTTP.Addr != "127.0.0.1:8080" || c.Log.Level != "info" || c.ShutdownTimeout != 10*time.Second) {
				t.Fatalf("defaults: %+v", c)
			}
			if tt.name == "yaml and environment" && (c.Env != "test" || c.HTTP.Addr != "localhost:8081" || c.Log.Level != "debug" || c.ShutdownTimeout != 2*time.Second) {
				t.Fatalf("precedence: %+v", c)
			}
		})
	}
}

func TestExplicitMissingFile(t *testing.T) {
	if _, err := load(filepath.Join(t.TempDir(), "missing.yaml"), "api", func(string) (string, bool) { return "", false }); err == nil {
		t.Fatal("missing config accepted")
	}
}
