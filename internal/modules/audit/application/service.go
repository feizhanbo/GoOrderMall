package application

import (
	"context"
	"ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"time"
)

type Store interface {
	Consume(context.Context, event.Envelope, api.Payload) error
	List(context.Context, api.Query) (api.Page, error)
}
type Service struct {
	Store   Store
	Timeout time.Duration
}

func (s Service) Consume(ctx context.Context, e event.Envelope) error {
	p, err := api.Decode(e)
	if err != nil {
		return tasks.Permanent(err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.Consume(ctx, e, p)
}
func (s Service) List(ctx context.Context, q api.Query) (api.Page, error) {
	if q.Page < 1 || q.PageSize < 1 || q.PageSize > 100 || q.Page-1 > uint64(9223372036854775807)/q.PageSize || (q.OperatorID != "" && !api.ID(q.OperatorID)) || (q.TargetID != "" && !api.ID(q.TargetID)) || (q.Module != "" && q.Module != "admin" && q.Module != "product" && q.Module != "inventory" && q.Module != "payment" && q.Module != "order" && q.Module != "tasks") || (q.From != nil && q.To != nil && !q.From.Before(*q.To)) {
		return api.Page{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return s.Store.List(ctx, q)
}
