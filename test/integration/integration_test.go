//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/jmoiron/sqlx"
	"io"
	"ordersys/internal/config"
	"ordersys/internal/platform/migrate"
	mysqlplatform "ordersys/internal/platform/mysql"
	redisplatform "ordersys/internal/platform/redis"
	"ordersys/test/support"
	"os"
	"strings"
	"testing"
	"time"
)

func runID(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, e := rand.Read(b[:]); e != nil {
		t.Fatal(e)
	}
	return hex.EncodeToString(b[:])
}
func configuration(t *testing.T) config.Config {
	t.Helper()
	c, e := config.Load(os.Getenv("ORDERSYS_TEST_CONFIG"), "worker")
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func database(t *testing.T) (*sqlx.DB, config.MySQL) {
	t.Helper()
	c := configuration(t).MySQL
	if c.User == "" {
		t.Fatal("ORDERSYS_MYSQL_USER is required; integration cannot skip")
	}
	c.Database = ""
	admin, e := mysqlplatform.Open(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { admin.Close() })
	var v string
	if e = admin.Get(&v, "SELECT VERSION()"); e != nil {
		t.Fatal(e)
	}
	if strings.SplitN(v, "-", 2)[0] != "8.0.12" {
		t.Fatalf("minimum-version acceptance requires MySQL 8.0.12; got %s", v)
	}
	name := "ordersys_fnd003_" + runID(t)
	if _, e = admin.Exec("CREATE DATABASE `" + name + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"); e != nil {
		t.Fatal(mysqlplatform.StatementError(e))
	}
	t.Log("created database", name, "server", v)
	t.Cleanup(func() {
		if _, e := admin.Exec("DROP DATABASE `" + name + "`"); e != nil {
			t.Errorf("cleanup database %s failed", name)
		}
	})
	c.Database = name
	db, e := mysqlplatform.Open(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	return db, c
}
func TestMySQLMigrationAndTransactions(t *testing.T) {
	db, _ := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var zone, mode, engine string
	if e := db.QueryRow("SELECT @@session.time_zone,@@session.sql_mode,@@session.default_storage_engine").Scan(&zone, &mode, &engine); e != nil || zone != "+00:00" || !strings.Contains(mode, "STRICT_TRANS_TABLES") || engine != "InnoDB" {
		t.Fatal("session invariants", zone, mode, engine, e)
	}
	for _, command := range []string{"up", "up", "status", "version", "down", "down", "up"} {
		if e := migrate.Run(ctx, db.DB, "fixtures", command, io.Discard); e != nil {
			t.Fatal(e)
		}
	}
	now := time.Date(2026, 11, 11, 0, 0, 0, 123000000, time.UTC)
	if _, e := db.Exec("INSERT INTO fnd_probe(id,quantity,occurred_at) VALUES(?,?,?)", uint64(^uint64(0)), 1, now); e != nil {
		t.Fatal(e)
	}
	var got struct {
		ID uint64    `db:"id"`
		At time.Time `db:"occurred_at"`
	}
	if e := db.Get(&got, "SELECT id,occurred_at FROM fnd_probe"); e != nil || got.ID != ^uint64(0) || !got.At.Equal(now) {
		t.Fatal("integer/time roundtrip", e, got)
	}
	tx, e := db.BeginTxx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("INSERT INTO fnd_probe VALUES(1,1,?,NULL)", now); e != nil {
		t.Fatal(e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	var count int
	if e = db.Get(&count, "SELECT COUNT(*) FROM fnd_probe WHERE id=1"); e != nil {
		t.Fatal(e)
	}
	if count != 0 {
		t.Fatal("rollback failed")
	}
	tx, e = db.BeginTxx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("INSERT INTO fnd_probe VALUES(1,1,?,NULL)", now); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	for _, query := range []string{"INSERT INTO fnd_probe VALUES(2,0,NOW(3),NULL)", "UPDATE fnd_probe SET quantity=0 WHERE id=1"} {
		if _, e = db.Exec(query); e == nil {
			t.Fatal("trigger did not reject")
		}
	}
	first, e := db.BeginTxx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer first.Rollback()
	var id uint64
	if e = first.Get(&id, "SELECT id FROM fnd_probe WHERE id=1 FOR UPDATE"); e != nil {
		t.Fatal(e)
	}
	second, e := db.BeginTxx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer second.Rollback()
	var ids []uint64
	if e = second.Select(&ids, "SELECT id FROM fnd_probe ORDER BY id FOR UPDATE SKIP LOCKED"); e != nil || len(ids) != 1 || ids[0] != ^uint64(0) {
		t.Fatal("skip locked", ids, e)
	}
}
func TestMySQLReconnect(t *testing.T) {
	_, c := database(t)
	proxy, e := support.NewProxy(c.Addr)
	if e != nil {
		t.Fatal(e)
	}
	defer proxy.Close()
	c.Addr = proxy.Addr()
	c.ReadTimeout = time.Second
	c.WriteTimeout = time.Second
	c.DialTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, e := mysqlplatform.Open(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	proxy.Block(true)
	if db.PingContext(ctx) == nil {
		t.Fatal("disconnect ignored")
	}
	proxy.Block(false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if db.PingContext(ctx) == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reconnect failed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
func TestRedisIntegration(t *testing.T) {
	c := configuration(t).Redis
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	proxy, e := support.NewProxy(c.Addr)
	if e != nil {
		t.Fatal(e)
	}
	defer proxy.Close()
	c.Addr = proxy.Addr()
	c.DialTimeout = time.Second
	c.ReadTimeout = time.Second
	c.WriteTimeout = time.Second
	client, e := redisplatform.Open(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	info, e := client.Info(ctx, "server").Result()
	if e != nil || !strings.Contains(info, "redis_version:5.0.14\r\n") {
		t.Fatal("Redis 5.0.14 baseline required")
	}
	key := "ordersys:test:fnd003:" + runID(t) + ":value"
	defer client.Del(context.Background(), key)
	if e = client.Set(ctx, key, "ok", 300*time.Millisecond).Err(); e != nil {
		t.Fatal(e)
	}
	value, e := client.Get(ctx, key).Result()
	if e != nil || value != "ok" {
		t.Fatal(value, e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		n, e := client.Exists(ctx, key).Result()
		if e != nil {
			t.Fatal(e)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("TTL failed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	proxy.Block(true)
	if client.Ping(ctx).Err() == nil {
		t.Fatal("disconnect ignored")
	}
	proxy.Block(false)
	if e = client.Ping(ctx).Err(); e != nil {
		t.Fatal("recovery", e)
	}
	t.Log("Redis 5.0.14 RESP2 read/write/TTL/disconnect/recovery passed")
}
func TestFullDesignDDL(t *testing.T) {
	db, _ := database(t)
	b, e := os.ReadFile("../../docs/OrderSys 数据库详细设计方案.md")
	if e != nil {
		t.Fatal(e)
	}
	statements, e := support.DesignStatements(string(b))
	if e != nil {
		t.Fatal(e)
	}
	for i, s := range statements {
		if _, e = db.Exec(s); e != nil {
			t.Fatalf("design statement %d: %v", i+1, mysqlplatform.StatementError(e))
		}
	}
	var count int
	if e = db.Get(&count, "SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE()"); e != nil || count != 14 {
		t.Fatal("trigger count", count, e)
	}
	t.Log(fmt.Sprintf("complete DDL: %d statements, %d triggers", len(statements), count))
}
