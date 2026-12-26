//go:build integration

package integration

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/url"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/event"
	"sync/atomic"
	"testing"
	"time"
)

// Drops only broker publisher ACK frames; the broker still receives the real fact.
func TestRabbitMQConfirmationTimeout(t *testing.T) {
	db := recordsDB(t)
	client, queue := broker(t)
	u, e := url.Parse(client.URL)
	if e != nil {
		t.Fatal("bad test URL")
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	target := u.Host
	done := make(chan error, 1)
	var dropped int32
	go func() {
		down, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer down.Close()
		up, err := net.DialTimeout("tcp", target, time.Second)
		if err != nil {
			done <- err
			return
		}
		defer up.Close()
		copied := make(chan struct{})
		go func() { io.Copy(up, down); up.Close(); close(copied) }()
		defer func() { down.Close(); up.Close(); <-copied }()
		for {
			var h [7]byte
			if _, err = io.ReadFull(up, h[:]); err != nil {
				done <- nil
				return
			}
			size := binary.BigEndian.Uint32(h[3:])
			if size > 16*1024*1024 {
				done <- io.ErrShortBuffer
				return
			}
			body := make([]byte, int(size)+1)
			if _, err = io.ReadFull(up, body); err != nil {
				done <- nil
				return
			}
			if h[0] == 1 && len(body) >= 5 && binary.BigEndian.Uint16(body[:2]) == 60 && binary.BigEndian.Uint16(body[2:4]) == 80 {
				atomic.AddInt32(&dropped, 1)
				continue
			}
			if _, err = down.Write(h[:]); err != nil {
				done <- nil
				return
			}
			if _, err = down.Write(body); err != nil {
				done <- nil
				return
			}
		}
	}()
	proxied := client
	u.Host = ln.Addr().String()
	proxied.URL = u.String()
	proxied.Timeout = 300 * time.Millisecond
	ctx := context.Background()
	tx := txStart(t, db)
	w, _ := outbox.Bind(tx, time.Second)
	if e = w.Append(ctx, outbox.Record{Envelope: envelope(), RoutingKey: "test.event"}); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	relay := outbox.Relay{Leases: outbox.Leases{DB: db.DB, Timeout: time.Second}, Publisher: proxied, Owner: "timeout", Lease: time.Minute, RetryDelay: time.Millisecond, Batch: 1, MaxAttempts: 3}
	before := time.Now()
	if e = relay.Once(ctx); e == nil {
		t.Fatal("missing confirmation reported success")
	}
	if time.Since(before) > 2*time.Second {
		t.Fatal("confirmation wait unbounded")
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy did not stop")
	}
	if atomic.LoadInt32(&dropped) != 1 {
		t.Fatal("did not drop actual broker ACK")
	}
	var state string
	if e = db.Get(&state, `SELECT status FROM outbox_events`); e != nil || state != "RETRY_WAIT" {
		t.Fatal(state, e)
	}
	if ok, e := client.ConsumeOne(ctx, queue, func(context.Context, event.Envelope) error { return nil }); e != nil || !ok {
		t.Fatal("broker did not retain published fact", ok, e)
	}
}
