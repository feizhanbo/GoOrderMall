//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	amqp "github.com/rabbitmq/amqp091-go"
	"io"
	"net"
	"ordersys/internal/bootstrap"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/rabbitmq"
	"ordersys/internal/shared/event"
	"testing"
	"time"
)

func broker(t *testing.T) (rabbitmq.Client, string) {
	t.Helper()
	c := configuration(t).RabbitMQ
	if c.URL == "" {
		t.Fatal("test RabbitMQ URL required")
	}
	name := "ordersys_test_" + runID(t)
	client := rabbitmq.Client{URL: c.URL, Exchange: name, Timeout: 2 * time.Second}
	queue := name + ".queue"
	conn, e := amqp.DialConfig(c.URL, amqp.Config{Dial: amqp.DefaultDial(2 * time.Second)})
	if e != nil {
		t.Fatal("RabbitMQ test connection failed")
	}
	ch, e := conn.Channel()
	if e != nil {
		conn.Close()
		t.Fatal(e)
	}
	t.Log("RabbitMQ server", conn.Properties["version"])
	t.Cleanup(func() {
		defer conn.Close()
		if _, e := ch.QueueDelete(queue, false, false, false); e != nil {
			t.Error("queue cleanup", e)
		}
		if e := ch.ExchangeDelete(name, false, false); e != nil {
			t.Error("exchange cleanup", e)
		}
	})
	if e = client.DeclareSubscription(context.Background(), queue, "test.*"); e != nil {
		t.Fatal(e)
	}
	return client, queue
}
func TestRelayLeaseRecovery(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	client, queue := broker(t)
	tx := txStart(t, db)
	w, _ := outbox.Bind(tx, time.Second)
	if e := w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test.recorded"}); e != nil {
		t.Fatal(e)
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	leases := outbox.Leases{DB: db.DB, Timeout: time.Second}
	claims, e := leases.Claim(ctx, "first", time.Minute, 1)
	if e != nil || len(claims) != 1 {
		t.Fatal(claims, e)
	}
	if second, e := leases.Claim(ctx, "second", time.Minute, 1); e != nil || len(second) != 0 {
		t.Fatal("double claimed", second, e)
	}
	// Publishing without Finish models termination after broker confirm, before DB writeback.
	if e = client.Publish(ctx, "test.recorded", envelope()); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`UPDATE outbox_events SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	next, e := leases.Claim(ctx, "second", time.Minute, 1)
	if e != nil || len(next) != 1 || next[0].Version != claims[0].Version+1 {
		t.Fatal(next, e)
	}
	if e = leases.Finish(ctx, claims[0], true, false, time.Second, 3, ""); !errors.Is(e, outbox.ErrLeaseLost) {
		t.Fatal("old worker overwrote", e)
	}
	if e = client.Publish(ctx, "test.recorded", envelope()); e != nil {
		t.Fatal(e)
	}
	if e = leases.Finish(ctx, next[0], true, false, time.Second, 3, ""); e != nil {
		t.Fatal(e)
	}
	handle := func(ctx context.Context, e event.Envelope) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		store, err := inbox.Bind(tx, time.Second)
		if err != nil {
			return err
		}
		_, err = store.Process(ctx, "fixture", e, func(ctx context.Context) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO effects VALUES('event',1)`)
			return err
		})
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	for i := 0; i < 2; i++ {
		ok, e := client.ConsumeOne(ctx, queue, handle)
		if e != nil || !ok {
			t.Fatal(ok, e)
		}
	}
	requireCount(t, db, "effects", 1)
	requireCount(t, db, "inbox_events", 1)
	// Committed effect with lost ACK: handler commits, then reports interrupted delivery.
	if e = client.Publish(ctx, "test.recorded", envelope()); e != nil {
		t.Fatal(e)
	}
	_, e = client.ConsumeOne(ctx, queue, func(ctx context.Context, e event.Envelope) error {
		if err := handle(ctx, e); err != nil {
			return err
		}
		return errors.New("simulate lost ACK after commit")
	})
	if e == nil {
		t.Fatal("expected interrupted ACK")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		ok, e := client.ConsumeOne(ctx, queue, handle)
		if e != nil {
			t.Fatal(e)
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unacked message not recovered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	requireCount(t, db, "effects", 1)
	// Failure before transaction commit must requeue and leave no side effect.
	if e = client.Publish(ctx, "test.recorded", envelope()); e != nil {
		t.Fatal(e)
	}
	_, e = client.ConsumeOne(ctx, queue, func(ctx context.Context, e event.Envelope) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		store, _ := inbox.Bind(tx, time.Second)
		_, err = store.Process(ctx, "fail", e, func(ctx context.Context) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO effects VALUES('rollback',1)`)
			if err != nil {
				return err
			}
			return errors.New("before commit")
		})
		return err
	})
	if e == nil {
		t.Fatal("expected failure")
	}
	requireCount(t, db, "effects", 1)
}
func TestRelayFailureAndWorker(t *testing.T) {
	db, dbCfg := database(t)
	ctx := context.Background()
	if e := migrate.Run(ctx, db.DB, "../../migrations", "up", io.Discard); e != nil {
		t.Fatal(e)
	}
	client, _ := broker(t)
	tx := txStart(t, db)
	w, _ := outbox.Bind(tx, time.Second)
	if e := w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "missing.route"}); e != nil {
		t.Fatal(e)
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: db.DB, Timeout: time.Second}, Publisher: client, Owner: "test", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 1, MaxAttempts: 2}
	if e := relay.Once(ctx); !errors.Is(e, rabbitmq.ErrUnroutable) {
		t.Fatal("mandatory return ignored", e)
	}
	var status string
	var retries int
	if e := db.QueryRow(`SELECT status,retry_count FROM outbox_events`).Scan(&status, &retries); e != nil || status != "RETRY_WAIT" || retries != 1 {
		t.Fatal(status, retries, e)
	}
	if _, e := db.Exec(`UPDATE outbox_events SET next_retry_at=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	if e := relay.Once(ctx); !errors.Is(e, rabbitmq.ErrUnroutable) {
		t.Fatal(e)
	}
	if e := db.Get(&status, `SELECT status FROM outbox_events`); e != nil || status != "DEAD" {
		t.Fatal(status, e)
	}
	if claims, e := relay.Leases.Claim(ctx, "test", time.Minute, 10); e != nil || len(claims) != 0 {
		t.Fatal("DEAD automatically reclaimed", e)
	}
	// Recovered original fact is routed by a live worker; no business handler is fabricated.
	if _, e := db.Exec(`UPDATE outbox_events SET status='RETRY_WAIT',next_retry_at=UTC_TIMESTAMP(3),routing_key='test.recorded'`); e != nil {
		t.Fatal(e)
	}
	cfg := configuration(t)
	cfg.MySQL = dbCfg
	cfg.MySQL.Enabled = true
	cfg.RabbitMQ.Enabled = true
	cfg.RabbitMQ.Exchange = client.Exchange
	cfg.RabbitMQ.Poll = 10 * time.Millisecond
	cfg.RabbitMQ.Lease = time.Minute
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bootstrap.RunWorker(runCtx, cfg, logger.New(io.Discard, "info", "worker")) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if e := db.Get(&status, `SELECT status FROM outbox_events`); e != nil {
			t.Fatal(e)
		}
		if status == "PUBLISHED" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not publish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not stop")
	}
	// Unavailable listener is a bounded recoverable publishing error.
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := listener.Addr().String()
	listener.Close()
	bad := rabbitmq.Client{URL: fmt.Sprintf("amqp://test:test@%s/", addr), Exchange: "test", Timeout: 100 * time.Millisecond}
	if e = bad.Publish(ctx, "test", envelope()); e == nil {
		t.Fatal("unavailable MQ reported success")
	}
}

func TestRelayClaimsAndPermanentFailure(t *testing.T) {
	db := recordsDB(t)
	ctx := context.Background()
	client, _ := broker(t)
	tx := txStart(t, db)
	w, _ := outbox.Bind(tx, time.Second)
	for i := 0; i < 8; i++ {
		e := envelope()
		e.EventID = fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
		if err := w.Append(ctx, outbox.Record{Envelope: e, RoutingKey: "test.event"}); err != nil {
			t.Fatal(err)
		}
	}
	if e := tx.Commit(); e != nil {
		t.Fatal(e)
	}
	l := outbox.Leases{DB: db.DB, Timeout: time.Second}
	type result struct {
		claims []outbox.Claim
		err    error
	}
	done := make(chan result, 8)
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func(i int) { <-start; c, e := l.Claim(ctx, fmt.Sprint(i), time.Minute, 1); done <- result{c, e} }(i)
	}
	close(start)
	seen := map[uint64]bool{}
	for i := 0; i < 8; i++ {
		r := <-done
		if r.err != nil || len(r.claims) != 1 {
			t.Fatal(r)
		}
		if seen[r.claims[0].ID] {
			t.Fatal("duplicate claim")
		}
		seen[r.claims[0].ID] = true
	}
	// All workers exited before publishing: expiration makes every fact recoverable.
	if _, e := db.Exec(`UPDATE outbox_events SET locked_until=TIMESTAMPADD(SECOND,-1,UTC_TIMESTAMP(3))`); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: l, Publisher: client, Owner: "recovered", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 8, MaxAttempts: 3}
	if e := relay.Once(ctx); e != nil {
		t.Fatal(e)
	}
	var n int
	if e := db.Get(&n, `SELECT COUNT(*) FROM outbox_events WHERE status='PUBLISHED'`); e != nil || n != 8 {
		t.Fatal(n, e)
	}
	if _, e := db.Exec(`UPDATE outbox_events SET status='NEW',payload='[]' WHERE id=(SELECT chosen FROM (SELECT MIN(id) chosen FROM outbox_events) x)`); e != nil {
		t.Fatal(e)
	}
	if e := relay.Once(ctx); !errors.Is(e, outbox.ErrInvalidEvent) {
		t.Fatal(e)
	}
	if e := db.Get(&n, `SELECT COUNT(*) FROM outbox_events WHERE status='DEAD'`); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}
func TestRabbitMQNack(t *testing.T) {
	client, queue := broker(t)
	ctx := context.Background()
	conn, e := amqp.DialConfig(client.URL, amqp.Config{Dial: amqp.DefaultDial(2 * time.Second)})
	if e != nil {
		t.Fatal("test broker connection failed")
	}
	defer conn.Close()
	ch, e := conn.Channel()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ch.QueueDelete(queue, false, false, false); e != nil {
		t.Fatal(e)
	}
	if _, e = ch.QueueDeclare(queue, true, false, false, false, amqp.Table{"x-max-length": int32(1), "x-overflow": "reject-publish"}); e != nil {
		t.Fatal(e)
	}
	if e = ch.QueueBind(queue, "test.*", client.Exchange, false, nil); e != nil {
		t.Fatal(e)
	}
	if e = client.Publish(ctx, "test.event", envelope()); e != nil {
		t.Fatal(e)
	}
	if e = client.Publish(ctx, "test.event", envelope()); !errors.Is(e, rabbitmq.ErrNack) {
		t.Fatal("broker NACK ignored", e)
	}
}
