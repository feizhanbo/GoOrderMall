package infrastructure

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
)

//go:embed admit.lua
var admissionScript string

func AcceptedEvent(r api.Request) ([]byte, error) {
	str := func(v uint64) string { return strconv.FormatUint(v, 10) }
	payload, e := json.Marshal(map[string]any{"request_no": r.No, "user_id": str(r.User), "session_id": str(r.Session), "session_version": str(r.Version), "sku_id": str(r.SKU), "quantity": r.Quantity, "epoch": str(r.Epoch), "snapshot_digest": hex.EncodeToString(r.Snapshot)})
	if e != nil {
		return nil, e
	}
	data, e := json.Marshal(event.Envelope{EventID: r.Event, EventType: "SeckillRequestAccepted", EventVersion: 1, OccurredAt: contract.Timestamp{Time: r.Created}, Producer: "seckill", AggregateType: "SeckillRequest", AggregateID: contract.ID(r.No), TraceID: r.Trace, Payload: payload})
	if e != nil {
		return nil, e
	}
	return data, nil
}

func (c Cache) Queue(ctx context.Context, r api.Request, a api.Activity, x api.Item, mode string) (string, error) {
	str := func(v uint64) string { return strconv.FormatUint(v, 10) }
	data, e := AcceptedEvent(r)
	if e != nil {
		return "", e
	}
	key := c.Key(api.Session{ID: r.Session, Epoch: r.Epoch})
	code, e := c.Client.Eval(ctx, admissionScript, []string{key, key + ":requests"}, mode, r.No, str(r.SKU), str(r.User), r.Quantity, str(r.Epoch), str(r.Session), str(r.Version), str(a.Version), str(r.Price), x.Limit, data, str(a.ID)).Text()
	if e != nil {
		return "", e
	}
	if code == "SYSTEM_BUSY" {
		return "", errors.New("seckill queue unavailable")
	}
	if code == "OK" {
		return "", nil
	}
	return code, nil
}

// Avoid creating new recovery work when a session is already offline.
func (c Cache) Ready(ctx context.Context, v api.Session) error {
	state, e := c.Client.HGet(ctx, c.Key(v), "state").Result()
	if e != nil {
		return e
	}
	if state != "READY" {
		return errors.New("seckill admission suspended")
	}
	return nil
}
