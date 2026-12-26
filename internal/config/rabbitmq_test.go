package config

import (
	"testing"
	"time"
)

func TestRabbitMQConfiguration(t *testing.T) {
	c := RabbitMQ{Enabled: true, URL: "amqp://test:test@localhost:5672/test", Exchange: "test", Timeout: time.Second, Lease: time.Minute, Poll: time.Second, RetryDelay: time.Second, Batch: 1, MaxAttempts: 3}
	if e := c.Validate(true); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*RabbitMQ){func(c *RabbitMQ) { c.URL = "bad" }, func(c *RabbitMQ) { c.Lease = c.Timeout }, func(c *RabbitMQ) { c.Batch = 0 }, func(c *RabbitMQ) { c.MaxAttempts = 0 }, func(c *RabbitMQ) { c.RetryDelay = 0 }} {
		copy := c
		mutate(&copy)
		if copy.Validate(true) == nil {
			t.Fatal("invalid config accepted")
		}
	}
	if c.Validate(false) == nil {
		t.Fatal("relay without MySQL accepted")
	}
}
