package outbox

import (
	"context"
	"errors"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"time"
)

type Publisher interface {
	Publish(context.Context, string, event.Envelope) error
}
type Relay struct {
	Leases            Leases
	Publisher         Publisher
	Owner             string
	Lease, RetryDelay time.Duration
	Batch             int
	MaxAttempts       uint32
	Log               func(eventID, traceID, status string)
}

func (r Relay) Once(ctx context.Context) error {
	if r.Publisher == nil || r.MaxAttempts == 0 || r.RetryDelay < time.Millisecond {
		return errors.New("invalid relay configuration")
	}
	claims, err := r.Leases.Claim(ctx, r.Owner, r.Lease, r.Batch)
	if err != nil {
		return err
	}
	var failures error
	// Only ordinary confirmed publications can be coalesced. Manual
	// attempts, returns, nacks and ambiguous results keep per-row handling.
	var confirmed []Claim
	var traces []string
	flush := func() {
		if len(confirmed) == 0 {
			return
		}
		err := r.Leases.finishPublished(ctx, confirmed)
		status := "published"
		if err != nil {
			status = "lease_or_storage_error"
			failures = errors.Join(failures, err)
		}
		if r.Log != nil {
			for i, c := range confirmed {
				r.Log(c.EventID, traces[i], status)
			}
		}
		confirmed = confirmed[:0]
		traces = traces[:0]
	}
	for _, claim := range claims {
		record, readErr := Read(ctx, r.Leases.DB, r.Leases.Timeout, claim.EventID)
		// A storage outage is not a permanent event error. Leave the lease for recovery.
		if readErr != nil {
			if r.Log != nil {
				r.Log(claim.EventID, record.Envelope.TraceID, "event_or_storage_error")
			}
			if errors.Is(readErr, ErrInvalidEvent) {
				readErr = errors.Join(readErr, r.Leases.Finish(ctx, claim, false, true, r.RetryDelay, r.MaxAttempts, "invalid_event"))
			}
			failures = errors.Join(failures, readErr)
			continue
		}
		publishErr := r.Publisher.Publish(ctx, record.RoutingKey, record.Envelope)
		if publishErr == nil && !claim.Manual {
			confirmed = append(confirmed, claim)
			traces = append(traces, record.Envelope.TraceID)
			if len(confirmed) == 16 {
				flush()
			}
			continue
		}
		flush()
		status := "published"
		if publishErr != nil {
			status = "retry"
		}
		finishErr := r.Leases.Finish(ctx, claim, publishErr == nil, false, tasks.Backoff(claim.Retries+1, r.RetryDelay, maxDelay(r.RetryDelay)), r.MaxAttempts, "publish_failed")
		if finishErr != nil {
			status = "lease_or_storage_error"
		}
		if r.Log != nil {
			r.Log(claim.EventID, record.Envelope.TraceID, status)
		}
		failures = errors.Join(failures, publishErr, finishErr)
	}
	flush()
	return failures
}

func maxDelay(base time.Duration) time.Duration {
	if base > time.Hour {
		return base
	}
	return time.Hour
}
