//go:build integration

package e2e

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"ordersys/internal/bootstrap"
	"ordersys/internal/config"
	"ordersys/internal/modules/admin"
	adminapi "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/risk"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/mysql"
	"ordersys/internal/platform/redis"
)

type suite struct {
	faults    *saleFaults
	load      bool
	consume   bool
	admission bool
	seckill   bool
	*testing.T
	ctx    context.Context
	cfg    config.Config
	db     *sql.DB
	client *http.Client
	root   string
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func secret(t *testing.T) string {
	var b [24]byte
	_, err := rand.Read(b[:])
	check(t, err)
	return hex.EncodeToString(b[:])
}

func addr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	a := l.Addr().String()
	check(t, l.Close())
	return a
}

func (s *suite) wait(label string, ok func() bool) {
	s.Helper()
	end := time.Now().Add(60 * time.Second)
	for !ok() {
		if time.Now().After(end) || s.ctx.Err() != nil {
			s.Fatalf("timeout waiting for %s", label)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// Production queue names are fixed. A unique exchange alone cannot isolate consumers.
func (s *suite) broker(name string) {
	u, err := url.Parse(s.cfg.RabbitMQ.URL)
	if err != nil || u.User == nil || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" || !regexp.MustCompile("^[A-Za-z0-9_.-]+$").MatchString(u.User.Username()) {
		s.Fatal("local RabbitMQ test URL required")
	}
	exe := os.Getenv("ORDERSYS_E2E_RABBITMQCTL")
	if exe == "" {
		exe = "rabbitmqctl"
	}
	ctl := func(args ...string) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, exe, args...).Run(); err != nil {
			s.Fatalf("rabbitmqctl %s: %v", args[0], err)
		}
	}
	ctl("add_vhost", name)
	s.Cleanup(func() { ctl("delete_vhost", name) })
	ctl("set_permissions", "-p", name, u.User.Username(), ".*", ".*", ".*")
	u.Path = "/" + name
	u.RawPath = ""
	s.cfg.RabbitMQ.URL = u.String()
}

func (s *suite) setup() {
	t := s.T
	cfg, err := config.Load(os.Getenv("ORDERSYS_TEST_CONFIG"), "worker")
	check(t, err)
	host, _, err := net.SplitHostPort(cfg.MySQL.Addr)
	if err != nil || cfg.Env != "test" || host != "127.0.0.1" && host != "localhost" {
		t.Fatal("local test configuration required")
	}
	cfg.HTTP.Addr = addr(t)
	cfg.Auth = config.Auth{Enabled: true, SigningKey: secret(t), Timeout: 10 * time.Second}
	cfg.Admin = config.Auth{Enabled: true, SigningKey: secret(t), Timeout: 10 * time.Second}
	cfg.Risk.HashKey = secret(t)
	cfg.Payment.MockEnabled = true
	cfg.Payment.CallbackKey = secret(t)
	cfg.Payment.CallbackURL = "http://" + cfg.HTTP.Addr
	cfg.Product.Enabled = true
	cfg.Inventory.Enabled = true
	cfg.Seckill.Enabled = s.seckill
	cfg.Seckill.Admission = s.admission
	cfg.Seckill.Consume = s.consume
	cfg.Cart.Enabled = true
	cfg.Order.Enabled = true
	cfg.Audit.ConsumerEnabled = true
	cfg.Tasks.Enabled = true
	cfg.RabbitMQ.Enabled = true
	cfg.RabbitMQ.Exchange = "ordersys.e2e"
	cfg.Tasks.Poll = 100 * time.Millisecond
	cfg.Tasks.Concurrency = 4
	cfg.RabbitMQ.Poll = 100 * time.Millisecond
	cfg.RabbitMQ.Batch = 10
	// Allow local broker setup to finish under race instrumentation.
	cfg.RabbitMQ.Timeout = 15 * time.Second
	cfg.RabbitMQ.Lease = 45 * time.Second
	cfg.DependencyTimeout = 5 * time.Second
	cfg.MySQL.Enabled = true
	cfg.MySQL.Database = ""
	cfg.MySQL.MaxOpen = 30
	if s.load {
		cfg.MySQL.MaxOpen = 24
		cfg.MySQL.MaxIdle = 24
	}
	master, err := mysql.Open(s.ctx, cfg.MySQL)
	check(t, err)
	t.Cleanup(func() { check(t, master.Close()) })
	// Never retain the provisioning connection across long test runs.
	master.SetMaxIdleConns(0)
	var version string
	check(t, master.GetContext(s.ctx, &version, "SELECT VERSION()"))
	t.Log("MySQL", version)
	if version != "8.0.12" {
		t.Fatal("expected MySQL 8.0.12")
	}
	name := "ordersys_e2e_" + secret(t)[:16]
	t.Log("isolated database and vhost", name)
	_, err = master.ExecContext(s.ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci")
	check(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, e := master.ExecContext(ctx, "DROP DATABASE "+name)
		check(t, e)
	})
	cfg.MySQL.Database = name
	db, err := mysql.Open(s.ctx, cfg.MySQL)
	check(t, err)
	s.db = db.DB
	t.Cleanup(func() { check(t, db.Close()) })
	check(t, migrate.Run(s.ctx, s.db, "../../migrations", "up", io.Discard))

	s.cfg = cfg
	s.broker(name)
	if s.faults != nil {
		s.faults.connect(s)
	}
	s.temporaryRedis()
	cfg = s.cfg
	check(t, cfg.Validate("worker"))
	check(t, cfg.Validate("api"))
	s.bootstrapAdmin()
}

func (s *suite) temporaryRedis() {
	t := s.T
	cfg := &s.cfg
	cfg.Redis.Enabled = true
	cfg.Redis.DB = 0
	cfg.Redis.Addr = addr(t)
	cfg.Redis.Password = secret(t)
	_, port, err := net.SplitHostPort(cfg.Redis.Addr)
	check(t, err)
	dir := t.TempDir()
	extra := ""
	if s.faults != nil {
		extra = "rename-command XACK disabled_ack\n"
	}
	configText := "bind 127.0.0.1\nport " + port + "\nrequirepass " + cfg.Redis.Password + "\nsave \"\"\n"
	exe := os.Getenv("ORDERSYS_E2E_REDIS_SERVER")
	if exe == "" {
		exe = "redis-server"
	}
	launch := func(extra string) {
		check(t, os.WriteFile(filepath.Join(dir, "redis.conf"), []byte(configText+extra), 0600))
		proc := exec.CommandContext(s.ctx, exe, "redis.conf")
		proc.Dir = dir
		check(t, proc.Start())
		var once sync.Once
		stop := func() {
			once.Do(func() {
				err := proc.Process.Kill()
				_ = proc.Wait() // An intentionally terminated server returns a non-zero exit status.
				if !errors.Is(err, os.ErrProcessDone) {
					check(t, err)
				}
			})
		}
		t.Cleanup(stop)
		if s.faults != nil {
			s.faults.stop = stop
		}
		s.wait("temporary Redis", func() bool {
			conn, e := net.DialTimeout("tcp", cfg.Redis.Addr, time.Second)
			if e != nil {
				return false
			}
			return conn.Close() == nil
		})
	}
	launch(extra)
	if s.faults != nil {
		s.faults.restart = func(empty bool) {
			if empty {
				dir = t.TempDir()
			}
			launch("")
		}
	}
}

func (s *suite) bootstrapAdmin() {
	t := s.T
	cfg := s.cfg
	cache, err := redis.Open(s.ctx, cfg.Redis)
	check(t, err)
	defer cache.Close()
	info, err := cache.Info(s.ctx, "server").Result()
	check(t, err)
	for _, line := range strings.Fields(info) {
		if strings.HasPrefix(line, "redis_version:") {
			t.Log(line)
		}
	}

	risks, err := risk.New(s.ctx, s.db, cache, []byte(cfg.Risk.HashKey), "ordersys:risk:", cfg.DependencyTimeout, logger.New(io.Discard, "info", "e2e"))
	check(t, err)
	svc, err := admin.New(s.ctx, s.db, []byte(cfg.Admin.SigningKey), risks, cfg.Admin.Timeout)
	check(t, err)
	pwd := secret(t)[:20] + "Ab1"
	_, err = svc.Manage(s.ctx, "", adminapi.Change{RequestID: secret(t)[:32], Operation: "bootstrap", Credentials: adminapi.Credentials{Account: "e2e_root", Password: pwd}})
	check(t, err)
	s.start("api", bootstrap.RunAPI)
	s.wait("API ready", func() bool {
		req, e := http.NewRequestWithContext(s.ctx, "GET", cfg.Payment.CallbackURL+"/ready", nil)
		check(t, e)
		r, e := s.client.Do(req)
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	s.root = s.field(s.post("", adminPath+"auth/login", obj{"account": "e2e_root", "password": pwd}, 200), "access_token")
}

func (s *suite) start(name string, run func(context.Context, config.Config, *logger.Logger) error) func() {
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan error, 1)
	go func() {
		err := run(ctx, s.cfg, logger.New(io.Discard, "info", name))
		if ctx.Err() == nil {
			s.Errorf("%s exited early: %v", name, err)
		}
		done <- err
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					check(s.T, err)
				}
			case <-time.After(30 * time.Second):
				s.Fatalf("%s shutdown timed out", name)
			}
		})
	}
	s.Cleanup(stop)
	return stop
}
