//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"testing"
	"time"

	"ordersys/internal/platform/inbox"
	mysqlplatform "ordersys/internal/platform/mysql"
	"ordersys/internal/platform/rabbitmq"
	"ordersys/internal/shared/event"
	"ordersys/test/support"
)

// Exit inside ConsumeOne so no deferred rollback, channel close or ACK can run.
func crashHandler(db *sql.DB, phase string) func(context.Context, event.Envelope) error {
	return func(ctx context.Context, msg event.Envelope) error {
		if phase == "before" {
			os.Exit(71)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		store, err := inbox.Bind(tx, 3*time.Second)
		if err != nil {
			return err
		}
		_, err = store.Process(ctx, "rel004", msg, func(ctx context.Context) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO effects VALUES(?,1) ON DUPLICATE KEY UPDATE n=n+1", msg.EventID)
			return err
		})
		if err != nil {
			return err
		}
		if phase == "during" {
			os.Exit(72)
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if phase == "after" {
			os.Exit(73)
		}
		return nil
	}
}

func TestConsumerCrash(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if phase := os.Getenv("ORDERSYS_REL004_CHILD"); phase != "" {
		cfg := configuration(t)
		cfg.MySQL.Database = os.Getenv("ORDERSYS_REL004_DB")
		queue := os.Getenv("ORDERSYS_REL004_QUEUE")
		if cfg.Env != "test" || !regexp.MustCompile("^ordersys_fnd003_[0-9a-f]{16}$").MatchString(cfg.MySQL.Database) || !regexp.MustCompile("^ordersys_test_[0-9a-f]{16}[.]queue$").MatchString(queue) {
			t.Fatal("unsafe fixture")
		}
		db, err := mysqlplatform.Open(ctx, cfg.MySQL)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mq := rabbitmq.Client{URL: cfg.RabbitMQ.URL, Exchange: queue[:len(queue)-6], Timeout: 10 * time.Second}
		_, err = mq.ConsumeOne(ctx, queue, crashHandler(db.DB, phase))
		t.Fatalf("expected interruption %s: %v", phase, err)
	}
	db := recordsDB(t)
	cfg := configuration(t).MySQL
	if err := db.GetContext(ctx, &cfg.Database, "SELECT DATABASE()"); err != nil {
		t.Fatal(err)
	}
	proxy, err := support.NewProxy(cfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	cfg.Addr = proxy.Addr()
	conn, err := mysqlplatform.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	mq, queue := broker(t)
	mq.Timeout = 5 * time.Second
	for i, phase := range []string{"before", "during", "after"} {
		msg := envelope()
		msg.EventID = fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
		if err = mq.Publish(ctx, "test.recorded", msg); err != nil {
			t.Fatal(err)
		}
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConsumerCrash$")
		child.Env = append(os.Environ(), "ORDERSYS_REL004_CHILD="+phase, "ORDERSYS_REL004_DB="+cfg.Database, "ORDERSYS_REL004_QUEUE="+queue)
		output, err := child.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 71+i {
			t.Fatalf("%s: %v %s", phase, err, output)
		}
		start := time.Now()
		want := i
		if phase == "after" {
			want++
		}
		requireCount(t, db, "effects", want)
		requireCount(t, db, "inbox_events", want)
		proxy.Block(true)
		for {
			called := false
			ok, e := mq.ConsumeOne(ctx, queue, func(c context.Context, v event.Envelope) error {
				called = true
				if v.EventID != msg.EventID || v.EventVersion != 1 {
					t.Fatal("wrong redelivery")
				}
				return crashHandler(conn.DB, "")(c, v)
			})
			if called && ok && e != nil {
				break
			}
			if e != nil || ok || time.Since(start) > 10*time.Second {
				t.Fatalf("expected DB outage and unacked delivery: %t %v", ok, e)
			}
			time.Sleep(30 * time.Millisecond)
		}
		requireCount(t, db, "effects", want)
		proxy.Block(false)
		for {
			ok, e := mq.ConsumeOne(ctx, queue, crashHandler(conn.DB, ""))
			if e != nil {
				t.Fatal(e)
			}
			if ok {
				break
			}
			if time.Since(start) > 15*time.Second {
				t.Fatal("missing redelivery")
			}
			time.Sleep(30 * time.Millisecond)
		}
		requireCount(t, db, "effects WHERE n=1", i+1)
		requireCount(t, db, "inbox_events WHERE status='PROCESSED'", i+1)
		t.Logf("exit=%s through DB outage and ACK: %s", phase, time.Since(start))
	}
}
