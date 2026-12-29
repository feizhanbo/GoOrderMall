//go:build integration

package e2e

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"ordersys/internal/bootstrap"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/rabbitmq"
)

func TestAsyncReliability(t *testing.T) { runTrade(t, true) }

func (s *suite) workers(pair bool) func() {
	first := s.start("worker", bootstrap.RunWorker)
	if !pair {
		return first
	}
	second := s.start("worker-2", bootstrap.RunWorker)
	return func() { first(); second() }
}

// Replay the original envelopes after refunds are terminal. With consumers
// stopped, verify the backlog before restart, then include unacked in the drain.
func (s *suite) replayTrade() {
	rows, err := s.db.QueryContext(s.ctx, "SELECT event_id FROM outbox_events WHERE event_type IN ('RefundSucceeded','OrderPaid','PaymentSucceeded') ORDER BY FIELD(event_type,'RefundSucceeded','OrderPaid','PaymentSucceeded'),id DESC")
	check(s.T, err)
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		check(s.T, rows.Scan(&id))
		ids = append(ids, id)
	}
	check(s.T, rows.Err())
	if len(ids) != 6 {
		s.Fatal("unexpected replay set", len(ids))
	}
	cfg := s.cfg.RabbitMQ
	mq := rabbitmq.Client{URL: cfg.URL, Exchange: cfg.Exchange, Timeout: cfg.Timeout}
	failures := s.count("worker_tasks WHERE task_type LIKE 'mq.%'")
	for _, id := range ids {
		r, err := outbox.Read(s.ctx, s.db, s.cfg.DependencyTimeout, id)
		check(s.T, err)
		if r.Envelope.EventVersion != 1 {
			s.Fatal("unexpected version")
		}
		for i := 0; i < 2; i++ {
			check(s.T, mq.Publish(s.ctx, r.RoutingKey, r.Envelope))
		}
	}
	s.wait("replay queued", func() bool { return s.queueDepth(6, 2, 4) })
	start := time.Now()
	stop := s.workers(true)
	s.wait("replay acknowledged", func() bool { return s.queueDepth(0, 0, 0) })
	stop()
	if s.count("worker_tasks WHERE task_type LIKE 'mq.%'") != failures {
		s.Fatal("replays diverted to failure tasks")
	}
	s.Logf("12 late reverse-order deliveries drained in %s including CLI check and shutdown", time.Since(start))
}

func (s *suite) queueDepth(refund, order, payment int) bool {
	exe := os.Getenv("ORDERSYS_E2E_RABBITMQCTL")
	if exe == "" {
		exe = "rabbitmqctl"
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, exe, "list_queues", "-p", s.cfg.MySQL.Database, "name", "messages").Output()
	check(s.T, err)
	want := map[string]int{"ordersys.refund.succeeded.v1": refund, "ordersys.order.paid.v1": order, "ordersys.payment.succeeded.v1": payment}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if n, ok := want[fields[0]]; ok && fields[1] == strconv.Itoa(n) {
			delete(want, fields[0])
		}
	}
	return len(want) == 0
}
