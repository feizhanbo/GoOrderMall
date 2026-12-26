package config

import (
	"fmt"
	"net"
	"strconv"
	"time"
)

type MySQL struct {
	Enabled         bool          `yaml:"enabled"`
	Addr            string        `yaml:"addr"`
	Database        string        `yaml:"database"`
	User            string        `yaml:"user"`
	Password        string        `yaml:"password"`
	MaxOpen         int           `yaml:"max_open"`
	MaxIdle         int           `yaml:"max_idle"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime"`
	DialTimeout     time.Duration `yaml:"dial_timeout"`
	ReadTimeout     time.Duration `yaml:"read_timeout"`
	WriteTimeout    time.Duration `yaml:"write_timeout"`
}
type Redis struct {
	Enabled      bool          `yaml:"enabled"`
	Addr         string        `yaml:"addr"`
	Password     string        `yaml:"password"`
	DB           int           `yaml:"db"`
	PoolSize     int           `yaml:"pool_size"`
	DialTimeout  time.Duration `yaml:"dial_timeout"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

func (c *Config) infrastructureDefaults() {
	c.MySQL = MySQL{Addr: "127.0.0.1:3308", MaxOpen: 10, MaxIdle: 5, ConnMaxLifetime: 5 * time.Minute, DialTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second}
	c.Redis = Redis{Addr: "127.0.0.1:6379", PoolSize: 10, DialTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second}
	c.DependencyTimeout = 2 * time.Second
}
func (c *Config) infrastructureEnv(lookup func(string) (string, bool)) error {
	for key, dst := range map[string]*string{"MYSQL_ADDR": &c.MySQL.Addr, "MYSQL_DATABASE": &c.MySQL.Database, "MYSQL_USER": &c.MySQL.User, "MYSQL_PASSWORD": &c.MySQL.Password, "REDIS_ADDR": &c.Redis.Addr, "REDIS_PASSWORD": &c.Redis.Password} {
		if value, ok := lookup("ORDERSYS_" + key); ok {
			*dst = value
		}
	}
	for key, dst := range map[string]*bool{"MYSQL_ENABLED": &c.MySQL.Enabled, "REDIS_ENABLED": &c.Redis.Enabled} {
		if value, ok := lookup("ORDERSYS_" + key); ok {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("ORDERSYS_%s must be boolean", key)
			}
			*dst = parsed
		}
	}
	for key, dst := range map[string]*int{"MYSQL_MAX_OPEN": &c.MySQL.MaxOpen, "MYSQL_MAX_IDLE": &c.MySQL.MaxIdle, "REDIS_DB": &c.Redis.DB, "REDIS_POOL_SIZE": &c.Redis.PoolSize} {
		if value, ok := lookup("ORDERSYS_" + key); ok {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("ORDERSYS_%s must be integer", key)
			}
			*dst = parsed
		}
	}
	for key, dst := range map[string]*time.Duration{"DEPENDENCY_TIMEOUT": &c.DependencyTimeout, "MYSQL_CONN_MAX_LIFETIME": &c.MySQL.ConnMaxLifetime, "MYSQL_DIAL_TIMEOUT": &c.MySQL.DialTimeout, "MYSQL_READ_TIMEOUT": &c.MySQL.ReadTimeout, "MYSQL_WRITE_TIMEOUT": &c.MySQL.WriteTimeout, "REDIS_DIAL_TIMEOUT": &c.Redis.DialTimeout, "REDIS_READ_TIMEOUT": &c.Redis.ReadTimeout, "REDIS_WRITE_TIMEOUT": &c.Redis.WriteTimeout} {
		if value, ok := lookup("ORDERSYS_" + key); ok {
			parsed, err := time.ParseDuration(value)
			if err != nil {
				return fmt.Errorf("ORDERSYS_%s must be duration", key)
			}
			*dst = parsed
		}
	}
	return nil
}
func validAddress(value string) bool {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n <= 65535
}
func (c Config) validateInfrastructure() error {
	if !c.MySQL.Enabled && !c.Redis.Enabled {
		return nil
	}
	if c.DependencyTimeout <= 0 {
		return fmt.Errorf("dependency_timeout must be positive")
	}
	m := c.MySQL
	if m.Enabled {
		if !validAddress(m.Addr) || m.Database == "" || m.User == "" {
			return fmt.Errorf("mysql requires valid addr, database and user")
		}
		if m.MaxOpen <= 0 || m.MaxIdle < 0 || m.MaxIdle > m.MaxOpen {
			return fmt.Errorf("invalid mysql connection pool")
		}
		if m.ConnMaxLifetime <= 0 || m.DialTimeout <= 0 || m.ReadTimeout <= 0 || m.WriteTimeout <= 0 {
			return fmt.Errorf("mysql timeouts must be positive")
		}
	}
	r := c.Redis
	if r.Enabled {
		if !validAddress(r.Addr) || r.DB < 0 || r.PoolSize <= 0 {
			return fmt.Errorf("invalid redis address, db or pool size")
		}
		if r.DialTimeout <= 0 || r.ReadTimeout <= 0 || r.WriteTimeout <= 0 {
			return fmt.Errorf("redis timeouts must be positive")
		}
	}
	return nil
}
