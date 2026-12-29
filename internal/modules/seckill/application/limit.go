package application

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/seckill/api"
	"ordersys/internal/modules/seckill/domain"
	db "ordersys/internal/modules/seckill/infrastructure"
	"time"
)

type Service struct {
	store   db.Store
	timeout time.Duration
}

var _ api.Limits = (*Service)(nil)

func New(conn *sql.DB, timeout time.Duration) (*Service, error) {
	if conn == nil || timeout <= 0 {
		return nil, errors.New("invalid seckill dependencies")
	}
	return &Service{db.Store{DB: conn}, timeout}, nil
}
func (s *Service) run(ctx context.Context, read bool, fn func(db.Tx) (api.Operation, error)) (api.Operation, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var op api.Operation
	e := s.store.Within(ctx, read, func(t db.Tx) error {
		var err error
		op, err = fn(t)
		return err
	})
	if e != nil {
		return api.Operation{}, e
	}
	return op, nil
}
func (s *Service) HoldLimit(ctx context.Context, h api.Hold) (api.Operation, error) {
	return s.run(ctx, false, func(t db.Tx) (api.Operation, error) { return t.Hold(h) })
}
func (s *Service) PurchaseLimit(ctx context.Context, no, order string) (api.Operation, error) {
	return s.finish(ctx, no, order, api.Purchased)
}
func (s *Service) ReleaseLimit(ctx context.Context, no, order string) (api.Operation, error) {
	return s.finish(ctx, no, order, api.Released)
}
func (s *Service) finish(ctx context.Context, no, order, status string) (api.Operation, error) {
	if !domain.Number(no) || (order != "" || status == api.Purchased) && !domain.Number(order) {
		return api.Operation{}, api.ErrInvalid
	}
	return s.run(ctx, false, func(t db.Tx) (api.Operation, error) { return t.Finish(no, order, status) })
}
func (s *Service) QueryLimit(ctx context.Context, no string) (api.Operation, error) {
	if !domain.Number(no) {
		return api.Operation{}, api.ErrInvalid
	}
	return s.run(ctx, true, func(t db.Tx) (api.Operation, error) { return t.Operation(no, false) })
}
func (s *Service) QueryBalance(ctx context.Context, k api.LimitKey) (b api.Balance, err error) {
	if !domain.ValidKey(k) {
		return b, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	err = s.store.Within(ctx, true, func(t db.Tx) error { var e error; b, e = t.Balance(k, false); return e })
	return
}
