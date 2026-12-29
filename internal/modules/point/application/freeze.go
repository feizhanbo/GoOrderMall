package application

import (
	"context"
	"ordersys/internal/modules/point/api"
)

func (s Service) Freeze(ctx context.Context, user uint64, order string, n int64) (api.Reservation, error) {
	if user == 0 || !valid("ORDER", order) || n <= 0 {
		return api.Reservation{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Freeze(ctx, user, order, n, s.Timeout)
}
func (s Service) ByOrder(ctx context.Context, order string) (api.Reservation, error) {
	if !valid("ORDER", order) {
		return api.Reservation{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.ByOrder(ctx, order)
}
func (s Service) Consume(ctx context.Context, no string) (api.Reservation, error) {
	return s.finish(ctx, no, "CONSUMED")
}
func (s Service) Release(ctx context.Context, no string) (api.Reservation, error) {
	return s.finish(ctx, no, "RELEASED")
}
func (s Service) finish(ctx context.Context, no, status string) (api.Reservation, error) {
	if !valid("ORDER", no) {
		return api.Reservation{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Finish(ctx, no, status, s.Timeout)
}
