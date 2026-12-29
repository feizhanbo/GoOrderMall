// Package rabbitmq implements bounded AMQP sessions; no delivery is auto-acked.
package rabbitmq

import (
	"context"
	"encoding/json"
	"errors"
	amqp "github.com/rabbitmq/amqp091-go"
	"net"
	"ordersys/internal/shared/event"
	"time"
)

var ErrUnavailable = errors.New("rabbitmq operation failed")
var ErrUnroutable = errors.New("rabbitmq mandatory return")
var ErrNack = errors.New("rabbitmq publish not acknowledged")

type Client struct {
	URL, Exchange string
	Timeout       time.Duration
}

func (c Client) session(ctx context.Context) (*amqp.Connection, *amqp.Channel, func(), error) {
	if c.URL == "" || c.Exchange == "" || c.Timeout <= 0 {
		return nil, nil, func() {}, errors.New("invalid rabbitmq configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	var socket net.Conn
	conn, err := amqp.DialConfig(c.URL, amqp.Config{Heartbeat: 10 * time.Second, Dial: func(network, addr string) (net.Conn, error) {
		s, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e != nil {
			return nil, e
		}
		socket = s
		deadline, _ := ctx.Deadline()
		if e = s.SetDeadline(deadline); e != nil {
			s.Close()
			return nil, e
		}
		go func() { <-ctx.Done(); s.Close() }()
		return s, nil
	}})
	if err != nil {
		if socket != nil {
			socket.Close()
		}
		cancel()
		return nil, nil, func() {}, ErrUnavailable
	}
	cleanup := func() { cancel(); socket.Close() }
	ch, err := conn.Channel()
	if err != nil {
		cleanup()
		return nil, nil, func() {}, ErrUnavailable
	}
	return conn, ch, cleanup, nil
}
func (c Client) Publish(ctx context.Context, key string, e event.Envelope) error {
	batch := c.NewBatch()
	defer batch.Close()
	return batch.Publish(ctx, key, e)
}

// Batch is scoped to one serial relay iteration. Only one confirmation
// can be outstanding. Never reuse a channel after a failed publication.
type Batch struct {
	client       Client
	ch           *amqp.Channel
	closeSession func()
	returns      <-chan amqp.Return
	confirms     <-chan amqp.Confirmation
}

func (c Client) NewBatch() *Batch { return &Batch{client: c} }
func (b *Batch) Close() {
	if b.closeSession != nil {
		b.closeSession()
		b.closeSession = nil
		b.ch = nil
	}
}
func (b *Batch) Publish(ctx context.Context, key string, e event.Envelope) (result error) {
	if err := e.Validate(); err != nil {
		return err
	}
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}

	defer func() {
		if result != nil {
			b.Close()
		}
	}()
	c := b.client
	if b.ch == nil {
		_, ch, closeSession, err := c.session(ctx)
		if err != nil {
			return err
		}
		b.ch, b.closeSession = ch, closeSession
		if err = ch.ExchangeDeclare(c.Exchange, "topic", true, false, false, false, nil); err != nil {
			return ErrUnavailable
		}
		if err = ch.Confirm(false); err != nil {
			return ErrUnavailable
		}
		b.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
		b.confirms = ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	}
	ch, returns, confirms := b.ch, b.returns, b.confirms
	if err = ch.PublishWithContext(ctx, c.Exchange, key, true, false, amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: e.EventID, Type: e.EventType, Body: body}); err != nil {
		return ErrUnavailable
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case _, ok := <-returns:
		if !ok {
			return ErrUnavailable
		}
		return ErrUnroutable
	case confirmation, ok := <-confirms:
		if !ok || !confirmation.Ack {
			return ErrNack
		}
		select {
		case _, ok := <-returns:
			if ok {
				return ErrUnroutable
			}
			return ErrUnavailable
		default:
			return nil
		}
	}
}

// DeclareSubscription creates only the explicitly supplied durable test/module topology.
func (c Client) DeclareSubscription(ctx context.Context, queue, key string) error {
	_, ch, closeSession, err := c.session(ctx)
	if err != nil {
		return err
	}
	defer closeSession()
	if err = ch.ExchangeDeclare(c.Exchange, "topic", true, false, false, false, nil); err != nil {
		return ErrUnavailable
	}
	if _, err = ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		return ErrUnavailable
	}
	if err = ch.QueueBind(queue, key, c.Exchange, false, nil); err != nil {
		return ErrUnavailable
	}
	return nil
}

// ConsumeOne invokes a module handler which returns nil only after local commit.
// Errors close the session without ACK, leaving the message available for retry.
// Callers must back off on errors; no unknown/poison message is silently dropped.
func (c Client) ConsumeOne(ctx context.Context, queue string, handle func(context.Context, event.Envelope) error) (bool, error) {
	if handle == nil {
		return false, errors.New("missing consumer handler")
	}
	return c.receive(ctx, queue, func(ctx context.Context, body []byte) error {
		var e event.Envelope
		if json.Unmarshal(body, &e) != nil || e.Validate() != nil {
			return errors.New("invalid consumer envelope")
		}
		return handle(ctx, e)
	})
}
func (c Client) receive(ctx context.Context, queue string, accept func(context.Context, []byte) error) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	_, ch, closeSession, err := c.session(ctx)
	if err != nil {
		return false, err
	}
	defer closeSession()
	d, ok, err := ch.Get(queue, false)
	if err != nil {
		return false, ErrUnavailable
	}
	if !ok {
		return false, nil
	}
	if err = accept(ctx, d.Body); err != nil {
		return true, err
	}
	// Wait for channel.close-ok before tearing down the TCP connection.
	// On a lost response the task key or module Inbox still fences re-delivery.
	if err = d.Ack(false); err != nil || ch.Close() != nil {
		return true, ErrUnavailable
	}
	return true, nil
}

func (c Client) Check(ctx context.Context) error {
	_, _, closeSession, err := c.session(ctx)
	defer closeSession()
	return err
}
