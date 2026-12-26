package config

import (
	"strings"
	"testing"
	"time"
)

func TestAdminRequirements(t *testing.T) {
	c := Config{}
	if c.validateAdmin("api") != nil {
		t.Fatal("disabled")
	}
	c.Admin = Auth{Enabled: true, Timeout: 5 * time.Second, SigningKey: strings.Repeat("a", 32)}
	if c.validateAdmin("api") == nil {
		t.Fatal("missing dependencies")
	}
	c.MySQL.Enabled = true
	c.Redis.Enabled = true
	c.Risk.HashKey = strings.Repeat("r", 32)
	if e := c.validateAdmin("api"); e != nil {
		t.Fatal(e)
	}
	c.Auth.SigningKey = c.Admin.SigningKey
	if c.validateAdmin("api") == nil {
		t.Fatal("shared key")
	}
	c.Audit.ConsumerEnabled = true
	if c.validateAdmin("worker") == nil {
		t.Fatal("missing broker")
	}
	c.RabbitMQ.Enabled = true
	if e := c.validateAdmin("worker"); e != nil {
		t.Fatal(e)
	}
}

func TestInventoryRequiresAdmin(t *testing.T) {
	c := Config{}
	if c.Inventory.Enabled {
		t.Fatal("must default off")
	}
	c.Inventory.Enabled = true
	if c.validateAdmin("api") == nil {
		t.Fatal("inventory without admin")
	}
	c.MySQL.Enabled, c.RabbitMQ.Enabled = true, true
	if c.validateAdmin("worker") == nil {
		t.Fatal("missing audit consumer")
	}
	c.Audit.ConsumerEnabled = true
	c.Audit.Queue = "ordersys.inventory.reservation.released.v1"
	if c.validateAdmin("worker") == nil {
		t.Fatal("shared queue")
	}
	c.Audit.Queue = "audit"
	if err := c.validateAdmin("worker"); err != nil {
		t.Fatal(err)
	}
}
