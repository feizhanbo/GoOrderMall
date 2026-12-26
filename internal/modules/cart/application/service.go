package application

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/cart/api"
	"ordersys/internal/modules/cart/domain"
	"ordersys/internal/modules/cart/infrastructure"
	product "ordersys/internal/modules/product/api"
	"time"
)

type Service struct {
	store    infrastructure.Store
	products product.Service
	timeout  time.Duration
}

var _ api.Service = (*Service)(nil)

func New(ctx context.Context, db *sql.DB, p product.Service, timeout time.Duration) (*Service, error) {
	if db == nil || p == nil || timeout <= 0 {
		return nil, errors.New("invalid cart dependencies")
	}
	s := &Service{infrastructure.Store{DB: db}, p, timeout}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if e := s.store.Check(ctx); e != nil {
		return nil, e
	}
	return s, nil
}

type Line struct {
	Item api.Item
	View product.SKUView
}

func (s *Service) GetSelection(ctx context.Context, uid uint64, ids []uint64) ([]api.Item, error) {
	if uid == 0 || domain.ValidateIDs(ids) != nil {
		return nil, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	items, e := s.store.List(ctx, uid)
	if e != nil {
		return nil, e
	}
	return domain.Select(items, ids)
}
func (s *Service) List(ctx context.Context, uid uint64) ([]Line, error) {
	if uid == 0 {
		return nil, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	items, e := s.store.List(ctx, uid)
	if e != nil {
		return nil, e
	}
	out := make([]Line, len(items))
	if len(items) == 0 {
		return out, nil
	}
	ids := make([]uint64, len(items))
	for i, v := range items {
		ids[i] = v.SKUID
	}
	views, e := s.products.GetSKUViews(ctx, ids, true)
	if e != nil {
		return nil, e
	}
	for i, v := range items {
		out[i] = Line{v, views[v.SKUID]}
	}
	return out, nil
}
func (s *Service) view(ctx context.Context, sku uint64, require bool) (product.SKUView, error) {
	m, e := s.products.GetSKUViews(ctx, []uint64{sku}, true)
	if e != nil {
		return product.SKUView{}, e
	}
	v := m[sku]
	if require && !v.Available {
		return v, domain.ErrUnavailable
	}
	return v, nil
}
func (s *Service) Add(ctx context.Context, uid, sku uint64, q int) (Line, error) {
	if uid == 0 || sku == 0 || !domain.Valid(q) {
		return Line{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	view, e := s.view(ctx, sku, true)
	if e != nil {
		return Line{}, e
	}
	var item api.Item
	e = s.store.Within(ctx, uid, true, func(c *infrastructure.Cart) error {
		next, e := domain.Add(c.Items, sku, q)
		if e != nil {
			return e
		}
		item = next
		return c.Save(&item)
	})
	if e != nil {
		return Line{}, e
	}
	return Line{item, view}, nil
}
func (s *Service) Patch(ctx context.Context, uid, id uint64, q *int, selected *bool) (Line, error) {
	if uid == 0 || id == 0 || q == nil && selected == nil || q != nil && !domain.Valid(*q) {
		return Line{}, api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	owned, e := s.GetSelection(ctx, uid, []uint64{id})
	if e != nil {
		return Line{}, e
	}
	sku := owned[0].SKUID
	view, e := s.view(ctx, sku, q != nil)
	if e != nil {
		return Line{}, e
	}
	var item api.Item
	// Re-read under lock after the product call. Never overwrite an omitted field from the earlier read.
	e = s.store.Within(ctx, uid, false, func(c *infrastructure.Cart) error {
		for _, v := range c.Items {
			if v.ID != id || v.SKUID != sku {
				continue
			}
			item = v
			if q != nil {
				item.Quantity = *q
			}
			if selected != nil {
				item.Selected = *selected
			}
			if item == v {
				return nil
			}
			return c.Save(&item)
		}
		return api.ErrMissing
	})
	if e != nil {
		return Line{}, e
	}
	return Line{item, view}, nil
}
func (s *Service) Delete(ctx context.Context, uid, id uint64) error {
	if uid == 0 || id == 0 {
		return api.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	e := s.store.Within(ctx, uid, false, func(c *infrastructure.Cart) error {
		for _, v := range c.Items {
			if v.ID == id {
				return c.Delete(id)
			}
		}
		return nil
	})
	if errors.Is(e, api.ErrMissing) {
		return nil
	}
	return e
}
