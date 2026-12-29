package tasks

import (
	"context"
	"errors"
	"time"
)

type Handler func(context.Context, Task) error
type Registration struct {
	Type        string
	Handler     Handler
	Concurrency int
	Timeout     time.Duration
}

// Registrations are copied and validated before the runner starts; never mutated live.
func validateRegistrations(entries []Registration) error {
	seen := map[string]bool{}
	for _, e := range entries {
		if !validText(e.Type, 64) || e.Handler == nil || e.Concurrency < 1 || e.Timeout <= 0 || seen[e.Type] {
			return errors.New("invalid or duplicate task registration")
		}
		seen[e.Type] = true
	}
	return nil
}

type retryable struct{ cause error }

func (e retryable) Error() string { return "retryable task failure" }
func (e retryable) Unwrap() error { return e.cause }
func Retryable(err error) error {
	if err == nil {
		return nil
	}
	return retryable{err}
}

type permanent struct{ cause error }

func (e permanent) Error() string { return "permanent task failure" }
func (e permanent) Unwrap() error { return e.cause }
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanent{err}
}
func invoke(ctx context.Context, h Handler, t Task) (err error) {
	completed := false
	defer func() {
		if !completed {
			_ = recover()
			err = panicFailure{}
		}
	}()
	err = h(ctx, t)
	completed = true
	return err
}

type panicFailure struct{}

func (panicFailure) Error() string      { return "task handler panicked" }
func IsPermanent(err error) bool        { var p permanent; return errors.As(err, &p) }
func classify(err error) (bool, string) { return Classify(err) }
func Classify(err error) (bool, string) {
	if err == nil {
		return false, ""
	}
	var p panicFailure
	if errors.As(err, &p) {
		return false, "panic"
	}
	var unknown uncertain
	if errors.As(err, &unknown) {
		return true, "uncertain"
	}
	var terminal permanent
	if errors.As(err, &terminal) {
		return false, "permanent"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true, "timeout"
	}
	var r retryable
	if errors.As(err, &r) {
		return true, "retryable"
	}
	return false, "unclassified"
}

// Uncertain permits automated fact checks but never an operator override.
type uncertain struct{ error }

func Uncertain(err error) error { return uncertain{err} }
