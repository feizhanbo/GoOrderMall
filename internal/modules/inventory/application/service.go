package application

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
	db "ordersys/internal/modules/inventory/infrastructure"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Service struct {
	store   db.Store
	timeout time.Duration
}

var _ api.Service = (*Service)(nil)
var _ api.Management = (*Service)(nil)

func New(ctx context.Context, conn *sql.DB, timeout time.Duration) (*Service, error) {
	if conn == nil || timeout <= 0 {
		return nil, errors.New("invalid inventory dependencies")
	}
	s := &Service{db.Store{DB: conn}, timeout}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if e := s.store.Check(ctx); e != nil {
		return nil, e
	}
	return s, nil
}
func (s *Service) run(ctx context.Context, read bool, fn func(db.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.store.Within(ctx, read, fn)
}
func digest(v any) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	d := sha256.Sum256(b)
	return d[:], nil
}
func (s *Service) Adjust(ctx context.Context, actor api.Actor, a api.Adjustment) (bool, error) {
	if actor.AdminID == 0 || !domain.Number(actor.RequestID) || !domain.Number(a.No) || strings.TrimSpace(a.Reason) == "" || !utf8.ValidString(a.Reason) || utf8.RuneCountInString(a.Reason) > 500 || len(a.Items) == 0 {
		return false, api.ErrInvalid
	}
	a.Items = append([]api.Change(nil), a.Items...)
	sort.Slice(a.Items, func(i, j int) bool { return a.Items[i].SKU < a.Items[j].SKU })
	for i, x := range a.Items {
		if x.SKU == 0 || x.Warehouse != api.DefaultWarehouse || x.Delta == 0 || i > 0 && x.SKU == a.Items[i-1].SKU {
			return false, api.ErrInvalid
		}
	}
	d, e := digest(struct {
		Actor      uint64
		Adjustment api.Adjustment
	}{actor.AdminID, a})
	if e != nil {
		return false, e
	}
	var created bool
	e = s.run(ctx, false, func(t db.Tx) error {
		id, ok, err := t.Adjustment(a, actor.AdminID, d)
		created = ok
		if err != nil || !ok {
			return err
		}
		for _, x := range a.Items {
			if err = t.Move(x.SKU, a.No, domain.Adjust, x.Delta); err != nil {
				return err
			}
			if err = t.AddChange(a.No, x); err != nil {
				return err
			}
		}
		uid := contract.ID(strconv.FormatUint(actor.AdminID, 10))
		target := contract.ID(strconv.FormatUint(id, 10))
		after, err := json.Marshal(map[string]string{"adjustment_no": a.No})
		if err != nil {
			return err
		}
		p := audit.Payload{OperatorType: "ADMIN", OperatorID: &uid, Module: "inventory", Action: "inventory.adjust", TargetType: "InventoryAdjustment", TargetID: target, RequestID: actor.RequestID, Reason: a.Reason, After: after}
		return s.emit(t, "AdminOperationRecorded", "audit.operation.recorded.v1", p.TargetType, target, actor.TraceID, p)
	})
	if e != nil {
		return false, fmt.Errorf("adjust %q: %w", a.No, e)
	}
	return created, nil
}
func (s *Service) emit(t db.Tx, kind, key, aggregate string, id contract.ID, trace string, payload any) error {
	uuid, e := db.UUID()
	if e != nil {
		return e
	}
	body, e := json.Marshal(payload)
	if e != nil {
		return e
	}
	env := event.Envelope{EventID: uuid, EventType: kind, EventVersion: 1, OccurredAt: contract.Timestamp{Time: time.Now().UTC().Truncate(time.Millisecond)}, Producer: "inventory", AggregateType: aggregate, AggregateID: id, TraceID: trace, Payload: body}
	if kind == "AdminOperationRecorded" {
		if _, e = audit.Decode(env); e != nil {
			return e
		}
	}
	w, e := outbox.Bind(t.Tx, s.timeout)
	if e != nil {
		return e
	}
	return w.Append(t.Ctx, outbox.Record{Envelope: env, RoutingKey: key})
}
func (s *Service) Reserve(ctx context.Context, r api.ReserveRequest) (api.Reservation, error) {
	var v api.Reservation
	if r.BizType != api.Normal || !domain.Number(r.BizNo) || r.UserID == 0 || len(r.Items) < 1 || len(r.Items) > 200 {
		return v, api.ErrInvalid
	}
	if r.ExpireAt != nil {
		at := r.ExpireAt.UTC().Truncate(time.Millisecond)
		if at.Year() < 1000 || at.Year() > 9999 {
			return v, api.ErrInvalid
		}
		r.ExpireAt = &at
	}
	r.Items = append([]api.Line(nil), r.Items...)
	sort.Slice(r.Items, func(i, j int) bool { return r.Items[i].SKU < r.Items[j].SKU })
	for i, x := range r.Items {
		if x.SKU == 0 || x.Warehouse != api.DefaultWarehouse || x.Quantity < 1 || x.Quantity > 999 || i > 0 && x.SKU == r.Items[i-1].SKU {
			return v, api.ErrInvalid
		}
	}
	d, e := digest(r)
	if e != nil {
		return v, e
	}
	e = s.run(ctx, false, func(t db.Tx) error {
		res, fresh, err := t.Create(r, d)
		if err != nil {
			return err
		}
		if fresh {
			for _, x := range r.Items {
				if err = t.Move(x.SKU, r.BizNo, domain.Reserve, int64(x.Quantity)); err != nil {
					return err
				}
			}
		}
		v = res
		return nil
	})
	if e != nil {
		return api.Reservation{}, fmt.Errorf("reserve %q: %w", r.BizNo, e)
	}
	return v, nil
}
func (s *Service) GetReservation(ctx context.Context, kind, no string) (api.Reservation, error) {
	var v api.Reservation
	if kind != api.Normal || !domain.Number(no) {
		return v, api.ErrInvalid
	}
	e := s.run(ctx, true, func(t db.Tx) error { var err error; v, _, _, err = t.Reservation(no, false); return err })
	if e != nil {
		return api.Reservation{}, e
	}
	return v, nil
}
func (s *Service) GetStock(ctx context.Context, sku uint64) (api.Stock, error) {
	var v api.Stock
	if sku == 0 {
		return v, api.ErrInvalid
	}
	e := s.run(ctx, true, func(t db.Tx) error {
		var err error
		v, _, err = t.Stock(sku, false)
		if errors.Is(err, sql.ErrNoRows) {
			return api.ErrMissing
		}
		return err
	})
	return v, e
}
func (s *Service) Confirm(ctx context.Context, no string) error {
	return s.finish(ctx, no, api.Confirmed, domain.Confirm)
}
func (s *Service) Release(ctx context.Context, no string) error {
	return s.finish(ctx, no, api.Released, domain.Release)
}
func (s *Service) finish(ctx context.Context, no, status, op string) error {
	if !domain.Number(no) {
		return api.ErrInvalid
	}
	e := s.run(ctx, false, func(t db.Tx) error {
		return s.finishTx(t, no, status, op)
	})
	if e != nil {
		return fmt.Errorf("%s reservation %q: %w", op, no, e)
	}
	return nil
}
func valid(f api.Filter) bool {
	return f.Page >= 1 && f.PageSize >= 1 && f.PageSize <= 100 && (f.Page-1) <= uint64(9223372036854775807)/f.PageSize
}
func (s *Service) Stocks(ctx context.Context, f api.Filter) (contract.Page[api.Stock], error) {
	var p contract.Page[api.Stock]
	if !valid(f) || f.Order != "" {
		return p, api.ErrInvalid
	}
	e := s.run(ctx, true, func(t db.Tx) error { var err error; p, err = t.Stocks(f); return err })
	return p, e
}
func (s *Service) Reservations(ctx context.Context, f api.Filter) (contract.Page[api.Reservation], error) {
	var p contract.Page[api.Reservation]
	if !valid(f) || f.SKU != 0 || f.Order != "" && !domain.Number(f.Order) {
		return p, api.ErrInvalid
	}
	e := s.run(ctx, true, func(t db.Tx) error { var err error; p, err = t.Reservations(f); return err })
	return p, e
}

func (s *Service) finishTx(t db.Tx, no, status, op string) error {
	v, id, _, e := t.Reservation(no, true)
	if e != nil {
		return e
	}
	if v.Status == status {
		return nil
	}
	if v.Status != api.Reserved {
		return api.ErrTerminal
	}
	for _, x := range v.Items {
		if e = t.Move(x.SKU, v.BizNo, op, int64(x.Quantity)); e != nil {
			return e
		}
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	if e = t.Finish(id, status, at); e != nil {
		return e
	}
	if status == api.Confirmed {
		return nil
	}
	v.Status = status
	return s.emit(t, "InventoryReservationReleased", api.ReleaseRoutingKey, "InventoryReservation", contract.ID(no), "", v)
}
