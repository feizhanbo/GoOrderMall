package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"ordersys/internal/config"
	"ordersys/internal/inspection"
	"ordersys/internal/modules/audit"
	inventory "ordersys/internal/modules/inventory/api"
	invapp "ordersys/internal/modules/inventory/application"
	invdb "ordersys/internal/modules/inventory/infrastructure"
	"ordersys/internal/modules/level"
	orderapp "ordersys/internal/modules/order/application"
	orderdb "ordersys/internal/modules/order/infrastructure"
	pay "ordersys/internal/modules/payment/application"
	paydb "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	pointdb "ordersys/internal/modules/point/infrastructure"
	products "ordersys/internal/modules/product/application"
	sec "ordersys/internal/modules/seckill/application"
	secdb "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/rabbitmq"
	journal "ordersys/internal/platform/recovery"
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
	var consumers []tasks.Registration
	recovery := func(queue string, handler func(context.Context, event.Envelope) error) rabbitmq.Recovery {
		r := rabbitmq.Recovery{Store: tasks.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}, Queue: queue, MaxAttempts: cfg.RabbitMQ.MaxAttempts, Delay: cfg.RabbitMQ.RetryDelay, Handle: handler}
		consumers = append(consumers, r.Registration())
		return r
	}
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
				r := recovery(queue, h)
				poll(queue, func(ctx context.Context) (bool, error) { return r.Once(ctx, mq) })
			}
			consume("ordersys.payment.succeeded.v1", paid.Consume)
			consume("ordersys.order.paid.v1", stock.ConsumePaid)
			if cfg.Seckill.Consume {
				feedback := sec.Feedback{Admission: sec.Admission{Campaigns: sec.Campaigns{Store: secdb.Store{DB: deps.db}, Timeout: cfg.DependencyTimeout, Inventory: stock, Cache: secdb.Cache{Client: deps.redis, Prefix: "ordersys:seckill:"}}}, Orders: rec}
				for _, route := range []string{"order.paid.v1", "order.closed.v1", inventory.ReleaseRoutingKey} {
					queue := "ordersys.seckill." + route
					if err = mq.DeclareSubscription(ctx, queue, route); err != nil {
						return err
					}
					consume(queue, feedback.ConsumeFact)
				}
				entries = append(entries, feedback.Jobs()...)
			}
			poll("mock.delivery", deliver.Once)
			if err = mq.DeclareSubscription(ctx, "ordersys.refund.succeeded.v1", "refund.succeeded.v1"); err != nil {
				return err
			}
			refunds := orderapp.RefundService{Store: rec.Store, Payment: svc.Store}
			executor := paydb.RefundWorker{Store: svc.Store, Provider: ch, Log: log}
			consume("ordersys.refund.succeeded.v1", refunds.Consume)
			poll("refund.delivery", deliver.RefundOnce)
			poll("refund.channel", executor.Once)
			poll("refund.sync", refunds.Once)
			reconciler := pay.Reconciler{Store: svc.Store, Provider: ch, Orders: orderdb.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}, Log: log}
			for _, kind := range []string{"PAYMENT", "REFUND"} {
				kind := kind
				wg.Add(1)
				go func() {
					defer wg.Done()
					for ctx.Err() == nil {
						more, err := reconciler.Once(ctx, kind)
						if err != nil && ctx.Err() == nil {
							log.Log("warn", "statement check deferred", map[string]any{"kind": kind})
						}
						if more {
							continue
						}
						select {
						case <-ctx.Done():
							return
						case <-time.After(5 * time.Second):
						}
					}
				}()
			}
			wg.Add(1)
			go func() { defer wg.Done(); svc.Run(ctx) }()
		}
		if cfg.Order.Enabled {
			levels := level.Service{DB: deps.db, Timeout: cfg.DependencyTimeout}
			source := orderdb.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					ok, err := levels.Deliver(ctx, source)
					if err != nil && ctx.Err() == nil {
						log.Log("warn", "membership contribution deferred", map[string]any{"module": "level"})
					}
					if ok && err == nil {
						continue
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
			}()
			scanner := inspection.Scanner{Levels: levels, Points: pointdb.Store{DB: deps.db}, Timeout: cfg.DependencyTimeout, Inventory: invdb.Store{DB: deps.db}, Orders: orderdb.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}, Payments: paydb.Store{DB: deps.db, Timeout: cfg.DependencyTimeout, Env: cfg.Env}, Journal: journal.Store{DB: deps.db, Timeout: cfg.DependencyTimeout}, Log: log}
			for _, stream := range []string{"inventory", "order", "point", "level"} {
				stream := stream
				wg.Add(1)
				go func() {
					defer wg.Done()
					for ctx.Err() == nil {
						more, err := scanner.Once(ctx, stream)
						if err != nil && ctx.Err() == nil {
							log.Log("warn", "inspection deferred", map[string]any{"stream": stream})
						}
						if err == nil && more {
							continue
						}
						select {
						case <-ctx.Done():
							return
						case <-time.After(5 * time.Second):
						}
					}
				}()
			}
			rec, err := orderRecovery(ctx, cfg, deps)
			if err != nil {
				return err
			}
			entries = append(entries, rec.Registrations()...)
			svc, _, err := paymentService(ctx, cfg, deps, log)
			if err != nil {
				return err
			}
			if !cfg.Payment.MockEnabled {
				svc.Channel = nil
			}
			closer := orderapp.Closing{Recovery: rec, Payments: pay.Closer{Service: svc}}
			entries = append(entries, closer.Registration())
			for _, route := range []string{"order.close.requested.v1", "order.closed.v1"} {
				if err = mq.DeclareSubscription(ctx, "ordersys."+route, route); err != nil {
					return err
				}
			}
			wake := recovery("ordersys.order.close.requested.v1", closer.Wake)
			wg.Add(2)
			go func() { defer wg.Done(); closer.Run(ctx, log) }()
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					ok, e := wake.Once(ctx, mq)
					if e == nil && ok {
						continue
					}
					delay := cfg.RabbitMQ.Poll
					if e != nil {
						delay = cfg.RabbitMQ.RetryDelay
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(delay):
					}
				}
			}()
			if cfg.Seckill.Consume {
				if err = mq.DeclareSubscription(ctx, "ordersys.seckill.order.created.v1", "seckill.order.created.v1"); err != nil {
					return err
				}
			}
			// Durable destinations are provisioned before the mandatory relay starts.
			for _, route := range []string{"point.granted.v1", "point.freeze.consumed.v1", "point.freeze.released.v1", "level.changed.v1"} {
				if err = mq.DeclareSubscription(ctx, "ordersys."+route, route); err != nil {
					return err
				}
			}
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
		auditConsumer := recovery(queue, audits.Consume)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				handled, e := auditConsumer.Once(ctx, mq)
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
	if cfg.Tasks.Enabled || len(consumers) > 0 {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		copied := append([]tasks.Registration(nil), consumers...)
		if cfg.Tasks.Enabled {
			copied = append(copied, entries...)
		}
		if cfg.Product.Enabled {
			copied = append(copied, productCache(deps, log).Registration())
		}
		if cfg.Seckill.Enabled {
			inv, e := invapp.New(ctx, deps.db, cfg.DependencyTimeout)
			if e != nil {
				return e
			}
			prod, e := products.New(ctx, deps.db, cfg.DependencyTimeout, productCache(deps, log))
			if e != nil {
				return e
			}
			campaigns := sec.Campaigns{Store: secdb.Store{DB: deps.db}, Products: prod, Inventory: inv, Cache: secdb.Cache{Client: deps.redis, Prefix: "ordersys:seckill:"}, Timeout: cfg.DependencyTimeout}
			copied = append(copied, campaigns.Registrations()...)
			if cfg.Seckill.Admission {
				admission := sec.Admission{Campaigns: campaigns}
				copied = append(copied, admission.Registration())
				if cfg.Seckill.Consume {
					rec, err := orderRecovery(ctx, cfg, deps)
					if err != nil {
						return err
					}
					consumer := sec.Consumer{Admission: admission, Orders: rec, Owner: hex.EncodeToString(id[:]), Lease: cfg.Tasks.Lease, Log: log}
					wg.Add(1)
					go func() { defer wg.Done(); consumer.Run(ctx) }()
					wg.Add(1)
					go func() { defer wg.Done(); consumer.Maintenance(ctx) }()
				}
			}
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
		relay := outbox.Relay{Leases: outbox.Leases{DB: deps.db, Timeout: cfg.DependencyTimeout}, Owner: owner, Lease: c.Lease, RetryDelay: c.RetryDelay, Batch: c.Batch, MaxAttempts: c.MaxAttempts, Log: func(id, trace, status string) {
			log.Log("info", "outbox delivery", map[string]interface{}{"event_id": id, "trace_id": trace, "status": status})
		}}
		log.Log("info", "Worker relay started", nil)
		for ctx.Err() == nil {
			// Share one bounded AMQP session for the batch, preserving a
			// mandatory return and publisher confirm for each event.
			publisher := (rabbitmq.Client{URL: c.URL, Exchange: c.Exchange, Timeout: c.Timeout}).NewBatch()
			relay.Publisher = publisher
			err := relay.Once(ctx)
			publisher.Close()
			if err != nil && ctx.Err() == nil {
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
