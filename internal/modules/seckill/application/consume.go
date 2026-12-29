package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
)

type Consumer struct {
	Admission
	Orders order.Seckill
	Owner  string
	Lease  time.Duration
	Log    interface {
		Log(string, string, map[string]interface{})
	}
}

var invalidMessage = errors.New("invalid seckill delivery")
var pending = errors.New("seckill request pending")

type work struct {
	request api.Request
	command order.CreateOrderCommand
	fence   uint64
}

// Ownership is a committed CAS. Never hold a Seckill transaction across calls to Order.
func (s Consumer) claim(ctx context.Context, d db.Delivery) (w work, e error) {
	var env event.Envelope
	if json.Unmarshal([]byte(d.Body), &env) != nil || env.Validate() != nil || env.EventType != "SeckillRequestAccepted" || env.EventVersion != 1 {
		return w, invalidMessage
	}
	e = s.Store.Within(ctx, false, func(t db.Tx) error {
		if err := t.Unpaused(d.Session); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return pending
		}
		r, err := t.Request(string(env.AggregateID), 0, 0, "", true)
		if errors.Is(err, api.ErrMissing) {
			return invalidMessage
		}
		if err != nil {
			return err
		}
		w.request = r
		expected, err := db.AcceptedEvent(r)
		if err != nil {
			return err
		}
		if r.Session == d.Session && r.Epoch > d.Epoch {
			return pending
		}
		if r.Session != d.Session || r.Epoch != d.Epoch || string(expected) != d.Body {
			return invalidMessage
		}
		switch r.Status {
		case "ORDER_CREATED", "REJECTED", "FAILED", "COMPENSATED":
			return nil
		case "ACCEPTED", "PROCESSING":
		default:
			return pending
		}
		var address, sku []byte
		var lease sql.NullTime
		c := order.CreateOrderCommand{Request: r.No, User: r.User, Session: r.Session, Version: r.Version, SKU: r.SKU, Quantity: uint64(r.Quantity), Price: r.Price}
		err = t.QueryRowContext(ctx, `SELECT version,locked_until,accepted_at,currency_code,address_snapshot,sku_snapshot FROM seckill_request WHERE request_no=?`, r.No).Scan(&w.fence, &lease, &c.Accepted.Time, &c.Currency, &address, &sku)
		if err != nil {
			return err
		}
		at, err := t.Now()
		if err != nil {
			return err
		}
		if lease.Valid && lease.Time.After(at) {
			return pending
		}
		var a, x map[string]any
		if json.Unmarshal(address, &a) != nil || json.Unmarshal(sku, &x) != nil || json.Unmarshal(address, &c.Address) != nil || json.Unmarshal(sku, &c.Item) != nil {
			return api.ErrState
		}
		raw, err := json.Marshal([]any{number(r.User), number(r.Session), number(r.Version), number(r.SKU), r.Quantity, a, x, r.Price, c.Currency})
		if err != nil {
			return err
		}
		hash := sha256.Sum256(raw)
		if !bytes.Equal(hash[:], r.Snapshot) || string(c.Address.ID) != number(r.Address) {
			return api.ErrState
		}
		op, err := t.Operation(r.No, true)
		if err != nil {
			return err
		}
		if op.Status != api.Held || op.SessionID != r.Session || op.SKU != r.SKU || op.UserID != r.User || op.Quantity != r.Quantity {
			return api.ErrExceeded
		}
		balance, err := t.Balance(op.LimitKey, true)
		if err != nil {
			return err
		}
		if balance.Reserved < r.Quantity || uint64(balance.Reserved)+uint64(balance.Purchased) > uint64(balance.Limit) {
			return api.ErrExceeded
		}
		w.command = c
		err = t.One("UPDATE seckill_request SET status='PROCESSING',version=version+1,locked_until=? WHERE request_no=? AND version=? AND status IN ('ACCEPTED','PROCESSING')", at.Add(s.Lease), r.No, w.fence)
		w.fence++
		return err
	})
	return
}

func (s Consumer) Consume(ctx context.Context, d db.Delivery) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	w, e := s.claim(ctx, d)
	if errors.Is(e, invalidMessage) {
		return s.quarantine(ctx, d, w.request)
	}
	if e != nil {
		return e
	}
	r := w.request
	switch r.Status {
	case "REJECTED":
		_, e = s.Cache.Queue(ctx, r, api.Activity{}, api.Item{}, "undo")
		return e
	case "ORDER_CREATED", "FAILED", "COMPENSATED":
		return nil
	}
	o, e := s.Orders.QueryByRequest(ctx, r.No)
	if errors.Is(e, order.ErrRequestMissing) || e == nil && o.Status == "CREATING" {
		o, e = s.Orders.CreateSeckillOrder(ctx, w.command, r.Trace)
	}
	if e != nil {
		return e
	}
	digest, e := w.command.Digest()
	if e != nil {
		return e
	}
	if digest != o.Digest || o.Request != r.No || o.No == "" || o.Amount != r.Price*uint64(r.Quantity) {
		return order.ErrRequestConflict
	}
	if o.Status == "CREATE_FAILED" && o.Deadline == nil {
		return s.failed(ctx, w, o)
	}
	if o.Reservation == "" || o.Deadline == nil {
		return pending
	}
	return s.Store.Within(ctx, false, func(t db.Tx) error {
		at, err := t.Now()
		if err != nil {
			return err
		}
		if err = t.One(`UPDATE seckill_request SET order_no=?,status='ORDER_CREATED',processed_at=?,locked_until=NULL,version=version+1
 WHERE request_no=? AND status='PROCESSING' AND version=? AND locked_until>UTC_TIMESTAMP(3)`, o.No, at, r.No, w.fence); err != nil {
			return err
		}
		id, err := identifier()
		if err != nil {
			return err
		}
		data, err := json.Marshal(map[string]any{"request_no": r.No, "order_no": o.No, "session_id": number(r.Session), "user_id": number(r.User), "sku_id": number(r.SKU), "quantity": r.Quantity, "reservation_no": o.Reservation, "amount": o.Amount, "currency": "CNY", "payment_deadline": o.Deadline})
		if err != nil {
			return err
		}
		writer, err := outbox.Bind(t.Tx, s.Timeout)
		if err != nil {
			return err
		}
		return writer.Append(ctx, outbox.Record{RoutingKey: "seckill.order.created.v1", Envelope: event.Envelope{EventID: id, EventType: "SeckillOrderCreated", EventVersion: 1, Producer: "seckill", AggregateType: "SeckillRequest", AggregateID: contract.ID(r.No), TraceID: r.Trace, OccurredAt: contract.Timestamp{Time: at}, Payload: data}})
	})
}

func (s Consumer) quarantine(ctx context.Context, d db.Delivery, r api.Request) error {
	hash := sha256.Sum256([]byte(d.Body))
	e := s.Store.Within(ctx, false, func(t db.Tx) error {
		err := t.One("INSERT INTO seckill_stream_quarantine(session_id,epoch,stream_id,message_digest) VALUES(?,?,?,?)", d.Session, d.Epoch, d.ID, hash[:])
		if errors.Is(err, api.ErrConflict) {
			return nil
		}
		return err
	})
	if e != nil {
		return e
	}
	s.warn("invalid seckill stream message", d)
	if r.Session == d.Session && r.Epoch == d.Epoch && (r.Status == "ACCEPTED" || r.Status == "PROCESSING") {
		return s.Cache.Repair(ctx, r, d)
	}
	return nil
}
func (s Consumer) warn(msg string, d db.Delivery) {
	if s.Log != nil {
		s.Log.Log("error", msg, map[string]interface{}{"session_id": d.Session, "epoch": d.Epoch, "stream_id": d.ID})
	}
}
func (s Consumer) Poll(ctx context.Context, key db.Stream) error {
	read, cancel := context.WithTimeout(ctx, s.Timeout)
	list, e := s.Cache.ReadGroup(read, key, s.Owner, s.Lease)
	cancel()
	if e != nil {
		return e
	}
	// Keep each delivery's transaction, lease and ACK independent. Bound
	// parallelism even when a poll contains both reclaimed and fresh messages.
	const parallel = 5
	slots := make(chan struct{}, parallel)
	done := make(chan error, len(list))
	for _, d := range list {
		slots <- struct{}{}
		go func(d db.Delivery) {
			defer func() { <-slots }()
			err := s.Consume(ctx, d)
			if err == nil {
				ack, stop := context.WithTimeout(ctx, s.Timeout)
				err = s.Cache.Ack(ack, d)
				stop()
			}
			if errors.Is(err, pending) {
				err = nil
			}
			if err != nil {
				s.warn("seckill delivery pending", d)
			}
			done <- err
		}(d)
	}
	var first error
	for range list {
		if err := <-done; err != nil && first == nil {
			first = err
		}
	}
	return first
}
func (s Consumer) Run(ctx context.Context) {
	tick := time.NewTicker(80 * time.Millisecond)
	defer tick.Stop()
	var after db.Stream
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		scan, cancel := context.WithTimeout(ctx, s.Timeout)
		keys, e := s.Store.Streams(scan, after)
		cancel()
		if e != nil {
			s.warn("seckill stream discovery failed", db.Delivery{})
			continue
		}
		for _, key := range keys {
			if ctx.Err() != nil {
				return
			}
			if err := s.Poll(ctx, key); err != nil {
				s.warn("seckill stream polling failed", db.Delivery{Stream: key})
			}
			after = key
		}
		if len(keys) < 32 {
			after = db.Stream{}
		}
	}
}
