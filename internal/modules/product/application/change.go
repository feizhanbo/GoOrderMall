package application

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/product/domain"
	db "ordersys/internal/modules/product/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"reflect"
	"time"
)

type Command struct {
	Action, Reason, Request, Trace string
	Actor, ID                      uint64
	Fields                         json.RawMessage
}
type change struct {
	kind                  string
	id                    uint64
	before, after, result any
	old                   db.Key
}

func (s *Service) Write(ctx context.Context, c Command) (any, error) {
	if c.Actor == 0 || !domain.Text(c.Reason, 512) {
		return nil, domain.Invalid
	}
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return nil, e
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	op, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	tx, e := s.DB.BeginTx(op, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	r := db.Store{Ctx: op, Tx: tx}
	var x change
	switch c.Action {
	case "category.create", "category.update":
		e = x.category(r, c)
	case "product.create", "product.update", "product.publish", "product.unpublish":
		e = x.product(r, c, "SPU"+uuid)
	case "sku.create", "sku.update":
		e = x.sku(r, c, "SKU"+uuid)
	default:
		return nil, domain.Invalid
	}
	if e != nil {
		return nil, e
	}
	if e = x.record(r, c, uuid, s.Timeout); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if x.old.ID != 0 {
		if e = s.Cache.Delete(ctx, x.old); e != nil {
			s.Cache.Warn("eviction deferred to worker", x.id)
		}
	}
	return x.result, nil
}
func (x *change) category(r db.Store, c Command) error {
	if e := r.Guard(true, 0, 0); e != nil {
		return e
	}
	cs, e := r.Categories()
	if e != nil {
		return e
	}
	tree := db.Tree(cs)
	v := db.Category{Category: domain.Category{Status: "ENABLED"}}
	if c.Action == "category.update" {
		old, ok := tree[c.ID]
		if !ok {
			return domain.Missing
		}
		x.before = old
		v.ID = c.ID
		v.Category = old
		// Decode nullable fields into fresh pointers to keep the before snapshot immutable.
		if old.Parent != nil {
			n := *old.Parent
			v.Parent = &n
		}
	}
	if json.Unmarshal(c.Fields, &v.Category) != nil || !v.Valid() {
		return domain.Invalid
	}
	levels := map[uint64]int{}
	if v.ID == 0 {
		n, _, e := domain.Chain(tree, v.ParentID())
		if e != nil {
			return e
		}
		if n >= 3 {
			return domain.State
		}
		v.Level = n + 1
	} else {
		tree[v.ID] = v.Category
		for id := range tree {
			level, _, e := domain.Chain(tree, id)
			if e != nil {
				return e
			}
			levels[id] = level
		}
		v.Level = levels[v.ID]
	}
	if e = r.SaveCategory(&v, cs, levels); e != nil {
		return e
	}
	x.kind, x.id, x.after, x.result = "Category", v.ID, v.Category, v
	return nil
}

type snapshot struct {
	domain.Info
	Status string `json:"status"`
}

func (x *change) product(r db.Store, c Command, no string) error {
	if e := r.Guard(true, c.ID, 0); e != nil {
		return e
	}
	v := db.Product{Summary: db.Summary{No: no, Status: "DRAFT"}, SKUs: []db.SKU{}}
	if c.Action != "product.create" {
		old, e := r.Detail(c.ID, true, nil)
		if e != nil {
			return e
		}
		v = old
		x.before = snapshot{old.Info, old.Status}
		x.old = db.Key{ID: v.ID, Version: v.Version}
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(c.Fields, &fields); e != nil {
		return domain.Invalid
	}
	if c.Action == "product.publish" || c.Action == "product.unpublish" {
		enabled := false
		if c.Action == "product.publish" && v.Status != "ON_SALE" {
			cs, e := r.Categories()
			if e != nil {
				return e
			}
			_, active, e := domain.Chain(db.Tree(cs), v.Category)
			if e == nil && active {
				for _, u := range v.SKUs {
					if u.Status == "ENABLED" {
						enabled = true
						break
					}
				}
			}
		}
		status, e := domain.Transition(v.Status, c.Action == "product.publish", enabled)
		if e != nil {
			return e
		}
		v.Status = status
	} else {
		if fields["images"] != nil {
			v.Images = nil
		}
		if fields["subtitle"] != nil {
			v.Subtitle = nil
		}
		if fields["description"] != nil {
			v.Description = nil
		}
		if json.Unmarshal(c.Fields, &v.Info) != nil || !v.Info.Valid() {
			return domain.Invalid
		}
		if e := r.RequireCategory(v.Category); e != nil {
			return e
		}
	}
	if e := r.SaveProduct(&v, fields["images"] != nil); e != nil {
		return e
	}
	x.kind, x.id, x.after, x.result = "Product", v.ID, snapshot{v.Info, v.Status}, v
	return nil
}
func (x *change) sku(r db.Store, c Command, no string) error {
	v := db.SKU{ProductID: c.ID, No: no, Variant: domain.Variant{Status: "ENABLED"}}
	if c.Action == "sku.create" {
		if e := r.Guard(false, c.ID, 0); e != nil {
			return e
		}
	} else {
		if e := r.Guard(false, 0, c.ID); e != nil {
			return e
		}
		old, e := r.SKU(c.ID, true)
		if e != nil {
			return e
		}
		v = old
		x.before = old.Variant
		var fields map[string]json.RawMessage
		if json.Unmarshal(c.Fields, &fields) != nil {
			return domain.Invalid
		}
		if fields["attributes"] != nil {
			v.Attributes = nil
		}
		if fields["weight_gram"] != nil {
			v.Weight = nil
		}
	}
	if json.Unmarshal(c.Fields, &v.Variant) != nil || !v.Valid() {
		return domain.Invalid
	}
	if !reflect.DeepEqual(x.before, v.Variant) {
		if e := r.SaveSKU(&v); e != nil {
			return e
		}
	}
	x.kind, x.id, x.after, x.result = "SKU", v.ID, v.Variant, v
	return nil
}
func (x change) record(r db.Store, c Command, uuid string, timeout time.Duration) error {
	now := time.Now().UTC().Truncate(time.Millisecond)
	id := contract.ID(fmt.Sprint(x.id))
	payload, e := json.Marshal(map[string]any{"operator_type": "ADMIN", "operator_id": fmt.Sprint(c.Actor), "module": "product", "action": c.Action, "target_type": x.kind, "target_id": id, "reason": c.Reason, "request_id": c.Request, "before_data": x.before, "after_data": x.after})
	if e != nil {
		return e
	}
	env := event.Envelope{EventID: uuid, EventType: "AdminOperationRecorded", EventVersion: 1, OccurredAt: contract.Timestamp{Time: now}, Producer: "product", AggregateType: x.kind, AggregateID: id, TraceID: c.Trace, Payload: payload}
	if _, e = audit.Decode(env); e != nil {
		return e
	}
	w, e := outbox.Bind(r.Tx, timeout)
	if e != nil {
		return e
	}
	if e = w.Append(r.Ctx, outbox.Record{Envelope: env, RoutingKey: "audit.operation.recorded.v1"}); e != nil {
		return e
	}
	if x.old.ID == 0 {
		return nil
	}
	q, e := tasks.Bind(r.Tx, timeout)
	if e != nil {
		return e
	}
	body, e := json.Marshal(x.old)
	if e != nil {
		return e
	}
	_, _, e = q.Enqueue(r.Ctx, tasks.Request{No: uuid, Key: fmt.Sprintf("product:%d:%d", x.id, x.old.Version), Type: db.TaskType, BizKey: string(id), TraceID: c.Trace, Payload: body, NextRunAt: now, MaxAttempts: 10})
	return e
}
