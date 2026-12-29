// Package config loads process configuration without global mutable state.
package config

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Seckill struct {
		Consume   bool `yaml:"consume"`
		Admission bool `yaml:"admission"`
		Enabled   bool `yaml:"enabled"`
	} `yaml:"seckill"`
	Payment struct {
		CallbackKey string `yaml:"callback_key"`
		CallbackURL string `yaml:"callback_url"`
		MockEnabled bool   `yaml:"mock_enabled"`
	} `yaml:"payment"`
	Order struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"order"`
	Inventory struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"inventory"`
	Cart struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"cart"`
	Product struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"product"`
	Admin             Auth          `yaml:"admin"`
	Audit             Audit         `yaml:"audit"`
	Auth              Auth          `yaml:"auth"`
	Risk              Risk          `yaml:"risk"`
	Tasks             Tasks         `yaml:"tasks"`
	RabbitMQ          RabbitMQ      `yaml:"rabbitmq"`
	MySQL             MySQL         `yaml:"mysql"`
	Redis             Redis         `yaml:"redis"`
	DependencyTimeout time.Duration `yaml:"dependency_timeout"`
	Env               string        `yaml:"env"`
	HTTP              struct {
		Addr           string   `yaml:"addr"`
		TrustedProxies []string `yaml:"trusted_proxies"`
	} `yaml:"http"`
	Log struct {
		Level string `yaml:"level"`
	} `yaml:"log"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
}

func Load(path, service string) (Config, error) {
	return load(path, service, os.LookupEnv)
}

func load(path, service string, lookup func(string) (string, bool)) (Config, error) {
	c := Config{Env: "local", ShutdownTimeout: 10 * time.Second}
	c.infrastructureDefaults()
	c.Auth.Timeout = 5 * time.Second
	c.Admin.Timeout = 5 * time.Second
	c.Audit.Queue = "ordersys.audit.operation.v1"
	c.Tasks = Tasks{Poll: time.Second, Lease: 30 * time.Second, RenewInterval: 10 * time.Second, ExecutionTimeout: 30 * time.Second, Concurrency: 1, RetryInitial: time.Second, RetryMax: time.Minute}
	c.RabbitMQ = RabbitMQ{Timeout: 3 * time.Second, Lease: 30 * time.Second, Poll: time.Second, RetryDelay: 5 * time.Second, Batch: 1, MaxAttempts: 10}
	c.HTTP.Addr = "127.0.0.1:8080"
	c.Log.Level = "info"
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return Config{}, fmt.Errorf("open config: %w", err)
		}
		defer f.Close()
		d := yaml.NewDecoder(f)
		d.KnownFields(true)
		if err := d.Decode(&c); err != nil {
			return Config{}, fmt.Errorf("decode config: invalid YAML fields or values")
		}
		var extra interface{}
		if err := d.Decode(&extra); err != io.EOF {
			return Config{}, fmt.Errorf("config must contain exactly one YAML document")
		}
	}
	for key, dst := range map[string]*string{
		"ORDERSYS_PAYMENT_CALLBACK_KEY": &c.Payment.CallbackKey, "ORDERSYS_PAYMENT_CALLBACK_URL": &c.Payment.CallbackURL, "ORDERSYS_ENV": &c.Env, "ORDERSYS_HTTP_ADDR": &c.HTTP.Addr, "ORDERSYS_LOG_LEVEL": &c.Log.Level,
		"ORDERSYS_RISK_HASH_KEY":     &c.Risk.HashKey,
		"ORDERSYS_AUTH_SIGNING_KEY":  &c.Auth.SigningKey,
		"ORDERSYS_ADMIN_SIGNING_KEY": &c.Admin.SigningKey,
	} {
		if v, ok := lookup(key); ok {
			*dst = v
		}
	}
	if v, ok := lookup("ORDERSYS_HTTP_TRUSTED_PROXIES"); ok {
		c.HTTP.TrustedProxies = nil
		if v != "" {
			for _, cidr := range strings.Split(v, ",") {
				c.HTTP.TrustedProxies = append(c.HTTP.TrustedProxies, strings.TrimSpace(cidr))
			}
		}
	}
	for key, dst := range map[string]*bool{"ORDERSYS_SECKILL_CONSUME": &c.Seckill.Consume, "ORDERSYS_SECKILL_ADMISSION": &c.Seckill.Admission, "ORDERSYS_SECKILL_ENABLED": &c.Seckill.Enabled, "ORDERSYS_PAYMENT_MOCK_ENABLED": &c.Payment.MockEnabled, "ORDERSYS_ORDER_ENABLED": &c.Order.Enabled, "ORDERSYS_INVENTORY_ENABLED": &c.Inventory.Enabled, "ORDERSYS_CART_ENABLED": &c.Cart.Enabled, "ORDERSYS_PRODUCT_ENABLED": &c.Product.Enabled, "ORDERSYS_ADMIN_ENABLED": &c.Admin.Enabled, "ORDERSYS_AUDIT_CONSUMER_ENABLED": &c.Audit.ConsumerEnabled} {
		if v, ok := lookup(key); ok {
			b, e := strconv.ParseBool(v)
			if e != nil {
				return Config{}, fmt.Errorf("%s must be boolean", key)
			}
			*dst = b
		}
	}
	if v, ok := lookup("ORDERSYS_ADMIN_TIMEOUT"); ok {
		d, e := time.ParseDuration(v)
		if e != nil {
			return Config{}, fmt.Errorf("ORDERSYS_ADMIN_TIMEOUT must be duration")
		}
		c.Admin.Timeout = d
	}
	if v, ok := lookup("ORDERSYS_AUTH_ENABLED"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("ORDERSYS_AUTH_ENABLED must be boolean")
		}
		c.Auth.Enabled = b
	}
	if v, ok := lookup("ORDERSYS_AUTH_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("ORDERSYS_AUTH_TIMEOUT must be duration")
		}
		c.Auth.Timeout = d
	}
	if v, ok := lookup("ORDERSYS_SHUTDOWN_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("ORDERSYS_SHUTDOWN_TIMEOUT must be a duration")
		}
		c.ShutdownTimeout = d
	}
	if err := c.infrastructureEnv(lookup); err != nil {
		return Config{}, err
	}
	if v, ok := lookup("ORDERSYS_RABBITMQ_URL"); ok {
		c.RabbitMQ.URL = v
	}
	if err := c.Validate(service); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) Validate(service string) error {
	if c.Payment.MockEnabled && ((c.Env != "local" && c.Env != "test") || !c.Order.Enabled || c.Audit.Queue == "ordersys.payment.succeeded.v1") {
		return fmt.Errorf("mock payment requires local/test, order and independent queues")
	}
	if c.Payment.MockEnabled {
		u, err := url.Parse(c.Payment.CallbackURL)
		key := c.Payment.CallbackKey
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") || len(strings.TrimSpace(key)) < 32 || key == c.Admin.SigningKey || key == c.Auth.SigningKey || key == c.Risk.HashKey || c.Audit.Queue == "ordersys.order.paid.v1" {
			return fmt.Errorf("mock payment requires API origin, independent queue and callback key")
		}
	}
	if c.Seckill.Consume && (!c.Seckill.Admission || !c.Order.Enabled || !c.Payment.MockEnabled) {
		return fmt.Errorf("seckill consumer requires test admission, order and mock payment")
	}
	if c.Seckill.Admission && (!c.Seckill.Enabled || c.Env != "test") {
		return fmt.Errorf("seckill admission requires enabled seckill in test")
	}
	if c.Seckill.Enabled && (!c.Inventory.Enabled || !c.Product.Enabled || service == "api" && (!c.Auth.Enabled || !c.Admin.Enabled) || service == "worker" && !c.Tasks.Enabled) {
		return fmt.Errorf("seckill requires inventory, product, authenticated API and worker tasks")
	}
	if c.Order.Enabled && (!c.Inventory.Enabled || service == "api" && !c.Cart.Enabled || service == "worker" && (!c.Tasks.Enabled || c.Audit.Queue == "ordersys.order.created.v1")) {
		return fmt.Errorf("order requires inventory, API cart and worker tasks with independent queues")
	}
	if service == "api" && c.Cart.Enabled && (!c.Auth.Enabled || !c.Product.Enabled) {
		return fmt.Errorf("cart requires auth and product")
	}
	if err := c.validateAdmin(service); err != nil {
		return err
	}
	if err := c.validateAuth(service); err != nil {
		return err
	}
	if err := c.validateRisk(); err != nil {
		return err
	}
	if service != "api" && service != "worker" {
		return fmt.Errorf("unknown service")
	}
	if c.Env != "local" && c.Env != "test" && c.Env != "prod" {
		return fmt.Errorf("env must be local, test or prod")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level must be debug, info, warn or error")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be positive")
	}
	if service == "api" {
		host, port, err := net.SplitHostPort(c.HTTP.Addr)
		if err != nil || strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n/") {
			return fmt.Errorf("http.addr must contain a host and port")
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("http.addr port must be between 1 and 65535")
		}
	}
	if err := c.RabbitMQ.Validate(c.MySQL.Enabled); err != nil {
		return err
	}
	if err := c.Tasks.Validate(c.MySQL.Enabled); err != nil {
		return err
	}
	return c.validateInfrastructure()
}
