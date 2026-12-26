package config

import "fmt"

type Audit struct {
	ConsumerEnabled bool   `yaml:"consumer_enabled"`
	Queue           string `yaml:"queue"`
}

func (c Config) ValidateAdminCommand() error {
	if !c.MySQL.Enabled || !c.Redis.Enabled || len(c.Admin.SigningKey) < 32 || len(c.Risk.HashKey) < 32 || c.Admin.SigningKey == c.Risk.HashKey || c.Admin.SigningKey == c.Auth.SigningKey || c.Admin.Timeout <= 0 {
		return fmt.Errorf("administrator requires MySQL, Redis, distinct signing/risk keys and positive timeout")
	}
	return nil
}
func (c Config) validateAdmin(service string) error {
	if service == "worker" && c.Inventory.Enabled && (!c.RabbitMQ.Enabled || !c.Audit.ConsumerEnabled || c.Audit.Queue == "ordersys.inventory.reservation.released.v1") {
		return fmt.Errorf("inventory worker requires RabbitMQ and an independent audit queue")
	}
	if service == "api" && c.Inventory.Enabled && !c.Admin.Enabled {
		return fmt.Errorf("inventory requires admin")
	}
	if c.Product.Enabled && (!c.MySQL.Enabled || !c.Redis.Enabled || (service == "worker" && !c.Tasks.Enabled)) {
		return fmt.Errorf("product requires MySQL, Redis, and worker tasks")
	}
	if service == "api" && c.Admin.Enabled {
		if e := c.ValidateAdminCommand(); e != nil {
			return e
		}
	}
	if service == "worker" && c.Audit.ConsumerEnabled && (!c.MySQL.Enabled || !c.RabbitMQ.Enabled) {
		return fmt.Errorf("audit consumer requires MySQL and RabbitMQ")
	}
	return nil
}
