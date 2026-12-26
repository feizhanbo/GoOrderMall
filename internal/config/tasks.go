package config

import (
	"errors"
	"time"
)

type Tasks struct {
	Enabled          bool          `yaml:"enabled"`
	Poll             time.Duration `yaml:"poll"`
	Lease            time.Duration `yaml:"lease"`
	RenewInterval    time.Duration `yaml:"renew_interval"`
	ExecutionTimeout time.Duration `yaml:"execution_timeout"`
	Concurrency      int           `yaml:"concurrency"`
	RetryInitial     time.Duration `yaml:"retry_initial"`
	RetryMax         time.Duration `yaml:"retry_max"`
}

func (c Tasks) Validate(mysql bool) error {
	if !c.Enabled {
		return nil
	}
	if !mysql || c.Poll <= 0 || c.Lease < time.Millisecond || c.RenewInterval <= 0 || c.RenewInterval >= c.Lease || c.ExecutionTimeout <= 0 || c.Concurrency < 1 || c.RetryInitial < time.Millisecond || c.RetryMax < c.RetryInitial {
		return errors.New("invalid task configuration; MySQL and bounded timing required")
	}
	return nil
}
