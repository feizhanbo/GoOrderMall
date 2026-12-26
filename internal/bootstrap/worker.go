package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"ordersys/internal/config"
	"ordersys/internal/modules/audit"
	inventory "ordersys/internal/modules/inventory/api"
	invapp "ordersys/internal/modules/inventory/application"
	orderapp "ordersys/internal/modules/order/application"
	"ordersys/internal/modules/payment/mock"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/rabbitmq"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"sync"
	"time"
)

func RunWorker(ctx context.Context, cfg config.Config, log *logger.Logger) error {
	return RunWorkerWithTasks(ctx, cfg, log, nil)
}

func RunWorkerWithTasks(ctx context.Context, cfg config.Config, log *logger.Logger, entries []tasks.Registration) error {
	if err := cfg.Validate("worker"); err != nil {
		return err
	}
	deps, err := openDependencies(ctx, cfg)
	if err != nil {
		return err
	}
	defer deps.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	// Retain release facts before starting the mandatory relay. Delivery to Order
	// is deliberately not simulated here.
	if cfg.Inventory.Enabled && cfg.RabbitMQ.Enabled {
		mq := rabbitmq.Client{URL: cfg.RabbitMQ.URL, Exchange: cfg.RabbitMQ.Exchange, Timeout: cfg.RabbitMQ.Timeout}
		if cfg.Payment.MockEnabled {
			svc, ch, err := paymentService(ctx, cfg, deps, log)
			if err != nil {
				return err
			}
			if err = mq.DeclareSubscription(ctx, "ordersys.payment.succeeded.v1", "payment.succeeded.v1"); err != nil {
				return err
			}
			if err = mq.DeclareSubscription(ctx, "ordersys.order.paid.v1", "order.paid.v1"); err != nil {
				return err
			}
			rec, err := orderRecovery(ctx, cfg, deps)
			if err != nil {
				return err
			}
			paid := orderapp.PaidConsumer{Store: rec.Store, Trades: svc.Store}
			stock, err := invapp.New(ctx, deps.db, cfg.DependencyTimeout)
			if err != nil {
				return err
			}
			deliver := mock.Delivery{Channel: ch, Origin: cfg.Payment.CallbackURL, Key: cfg.Payment.CallbackKey}
			poll := func(name string, once func(context.Context) (bool, error)) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for ctx.Err() == nil {
						handled, err := once(ctx)
						if err == nil && handled {
							continue
						}
						wait := cfg.RabbitMQ.Poll
						if err != nil && ctx.Err() == nil {
							wait = cfg.RabbitMQ.RetryDelay
							log.Log("warn", "payment chain retry", map[string]any{"consumer": name})
						}
						select {
						case <-ctx.Done():
							return
						case <-time.After(wait):
						}
					}
				}()
			}
			consume := func(queue string, h func(context.Context, event.Envelope) error) {
				poll(queue, func(ctx context.Context) (bool, error) { return mq.ConsumeOne(ctx, queue, h) })
			}
			consume("ordersys.payment.succeeded.v1", paid.Consume)
			consume("ordersys.order.paid.v1", stock.ConsumePaid)
			poll("mock.delivery", deliver.Once)
			wg.Add(1)
			go func() { defer wg.Done(); svc.Run(ctx) }()
		}
		if cfg.Order.Enabled {
			rec, err := orderRecovery(ctx, cfg, deps)
			if err != nil {
				return err
			}
			entries = append(entries, rec.Registrations()...)
			if err = mq.DeclareSubscription(ctx, "ordersys.order.created.v1", "order.created.v1"); err != nil {
				return err
			}
		}
		if e := mq.DeclareSubscription(ctx, "ordersys.inventory.reservation.released.v1", inventory.ReleaseRoutingKey); e != nil {
			return e
		}
	}
	if cfg.Audit.ConsumerEnabled {
		audits, e := audit.New(ctx, deps.db, cfg.DependencyTimeout)
		if e != nil {
			return e
		}
		queue := cfg.Audit.Queue
		if queue == "" {
			queue = "ordersys.audit.operation.v1"
		}
		mq := rabbitmq.Client{URL: cfg.RabbitMQ.URL, Exchange: cfg.RabbitMQ.Exchange, Timeout: cfg.RabbitMQ.Timeout}
		if e = mq.DeclareSubscription(ctx, queue, "audit.operation.recorded.v1"); e != nil {
			return e
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				handled, e := mq.ConsumeOne(ctx, queue, audits.Consume)
				delay := cfg.RabbitMQ.Poll
				if e != nil {
					delay = cfg.RabbitMQ.RetryDelay
					log.Log("warn", "audit consumption failed; retained for recovery", nil)
				} else if handled {
					continue
				}
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}()
	}
	taskErrors := make(chan error, 1)
	if cfg.Tasks.Enabled {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		copied := append([]tasks.Registration(nil), entries...)
		if cfg.Product.Enabled {
			copied = append(copied, productCache(deps, log).Registration())
		}
		entries = copied
		for i := range copied {
			if copied[i].Concurrency == 0 {
				copied[i].Concurrency = cfg.Tasks.Concurrency
			}
			if copied[i].Timeout == 0 {
				copied[i].Timeout = cfg.Tasks.ExecutionTimeout
			}
		}
		c := cfg.Tasks
		runner := tasks.Runner{Store: tasks.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}, Owner: hex.EncodeToString(id[:]), Lease: c.Lease, RenewInterval: c.RenewInterval, Poll: c.Poll, RetryInitial: c.RetryInitial, RetryMax: c.RetryMax, ShutdownTimeout: cfg.ShutdownTimeout, Registrations: copied, Log: func(t tasks.Task, status string) {
			log.Log("info", "task execution", map[string]interface{}{"task_no": t.No, "task_type": t.Type, "biz_key": t.BizKey, "trace_id": t.TraceID, "attempts": t.Attempts, "status": status})
		}}
		if err := runner.Validate(); err != nil {
			return err
		}
		wg.Add(1)
		go func() { defer wg.Done(); taskErrors <- runner.Run(ctx); cancel() }()
	}
	finish := func() error {
		cancel()
		wg.Wait()
		select {
		case err := <-taskErrors:
			return err
		default:
			return nil
		}
	}
	if cfg.RabbitMQ.Enabled {
		c := cfg.RabbitMQ
		owner := c.Owner
		if owner == "" {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return err
			}
			owner = hex.EncodeToString(id[:])
		}
		relay := outbox.Relay{Leases: outbox.Leases{DB: deps.db, Timeout: cfg.DependencyTimeout}, Publisher: rabbitmq.Client{URL: c.URL, Exchange: c.Exchange, Timeout: c.Timeout}, Owner: owner, Lease: c.Lease, RetryDelay: c.RetryDelay, Batch: c.Batch, MaxAttempts: c.MaxAttempts, Log: func(id, trace, status string) {
			log.Log("info", "outbox delivery", map[string]interface{}{"event_id": id, "trace_id": trace, "status": status})
		}}
		log.Log("info", "Worker relay started", nil)
		for ctx.Err() == nil {
			if err := relay.Once(ctx); err != nil && ctx.Err() == nil {
				log.Log("warn", "outbox relay iteration failed; retained for recovery", nil)
			}
			timer := time.NewTimer(c.Poll)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		log.Log("info", "Worker stopped", nil)
		return finish()
	}
	message := "Worker started"
	if len(entries) == 0 {
		message = "Worker started; no business tasks registered"
	}
	log.Log("info", message, map[string]interface{}{"registered_tasks": len(entries)})
	<-ctx.Done()
	log.Log("info", "Worker stopped", nil)
	return finish()
}
