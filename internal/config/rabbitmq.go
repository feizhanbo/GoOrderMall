package config

import (
	"errors"
	"net/url"
	"time"
	"unicode/utf8"
)

type RabbitMQ struct {
	Enabled     bool          `yaml:"enabled"`
	URL         string        `yaml:"url"`
	Exchange    string        `yaml:"exchange"`
	Owner       string        `yaml:"owner"`
	Timeout     time.Duration `yaml:"timeout"`
	Lease       time.Duration `yaml:"lease"`
	Poll        time.Duration `yaml:"poll"`
	RetryDelay  time.Duration `yaml:"retry_delay"`
	Batch       int           `yaml:"batch"`
	MaxAttempts uint32        `yaml:"max_attempts"`
}

func (c RabbitMQ) Validate(mysql bool) error {
	if !c.Enabled {
		return nil
	}
	u, e := url.Parse(c.URL)
	if e != nil || u.Host == "" || (u.Scheme != "amqp" && u.Scheme != "amqps") || !mysql || c.Exchange == "" || !utf8.ValidString(c.Exchange) || len(c.Exchange) > 255 || !utf8.ValidString(c.Owner) || utf8.RuneCountInString(c.Owner) > 128 || c.Timeout <= 0 || c.Lease <= c.Timeout || c.Poll <= 0 || c.RetryDelay < time.Millisecond || c.Batch < 1 || c.Batch > 1000 || c.MaxAttempts == 0 {
		return errors.New("invalid rabbitmq configuration; requires MySQL, URL, exchange and bounded timing")
	}
	return nil
}
