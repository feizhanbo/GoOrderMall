package rabbitmq

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
)

// Recovery transfers a failed delivery to the existing leased task runner.
// A redelivery after commit but before ACK must not bypass its retry budget.
type Recovery struct {
	Store       tasks.Store
	Queue       string
	MaxAttempts uint32
	Delay       time.Duration
	Handle      func(context.Context, event.Envelope) error
}

func digest(b []byte) string    { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (r Recovery) kind() string { return "mq." + digest([]byte(r.Queue))[:48] }

func (r Recovery) Registration() tasks.Registration {
	return tasks.Registration{Type: r.kind(), Concurrency: 1, Handler: func(ctx context.Context, t tasks.Task) error {
		var msg event.Envelope
		if json.Unmarshal(t.Payload, &msg) != nil || msg.Validate() != nil || msg.EventID != t.BizKey {
			return tasks.Permanent(errors.New("invalid delivery"))
		}
		return r.invoke(ctx, msg)
	}}
}
func (r Recovery) invoke(ctx context.Context, e event.Envelope) (err error) {
	defer func() {
		if recover() != nil {
			err = tasks.Permanent(errors.New("consumer panic"))
		}
	}()
	err = r.Handle(ctx, e)
	if err == nil || tasks.IsPermanent(err) {
		return err
	}
	return tasks.Retryable(err)
}

func (r Recovery) Once(ctx context.Context, c Client) (bool, error) {
	if r.Store.DB == nil || r.Store.Timeout <= 0 || r.Queue == "" || r.Handle == nil || r.MaxAttempts == 0 || r.Delay < time.Millisecond {
		return false, errors.New("invalid consumer recovery")
	}
	return c.receive(ctx, r.Queue, func(work context.Context, raw []byte) error {
		id := digest(append([]byte(r.Queue+"\x00"), raw...))
		key := "delivery:" + id
		if _, err := r.Store.ReadByKey(work, key); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var e event.Envelope
		valid := json.Unmarshal(raw, &e) == nil && e.Validate() == nil
		req := tasks.Request{No: id, Key: key, Type: r.kind(), BizKey: id, Payload: json.RawMessage("{}"), MaxAttempts: r.MaxAttempts, NextRunAt: time.Now().UTC().Add(r.Delay)}
		category := "invalid_event"
		retry := false
		if valid {
			handlerCtx, cancel := context.WithTimeout(work, c.Timeout/2)
			err := r.invoke(handlerCtx, e)
			cancel()
			if err == nil {
				return nil
			}
			retry, category = tasks.Classify(err)
			req.BizKey = e.EventID
			if retry {
				req.Payload = raw
			}
		}
		// A failed transfer leaves the original message unacknowledged.
		return r.Store.Capture(work, req, retry, category)
	})
}
