package application

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/product/api"
	"ordersys/internal/modules/product/domain"
	db "ordersys/internal/modules/product/infrastructure"
	"time"
)

type Service struct {
	DB      *sql.DB
	Timeout time.Duration
	Cache   db.Cache
}

var _ api.Service = (*Service)(nil)

func read[T any](ctx context.Context, s *Service, f func(db.Store) (T, error)) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return zero, e
	}
	defer tx.Rollback()
	v, e := f(db.Store{Ctx: ctx, Tx: tx})
	if e != nil {
		return zero, e
	}
	return v, tx.Commit()
}
func (s *Service) GetSKUViews(ctx context.Context, ids []uint64, all bool) (map[uint64]api.SKUView, error) {
	return read(ctx, s, func(r db.Store) (map[uint64]api.SKUView, error) { return r.Views(ids, all) })
}
func (s *Service) Query(ctx context.Context, kind string, id uint64, f db.Filter) (any, error) {
	var cached *db.Summary
	if kind == "product" && !f.Admin {
		version, e := db.Version(ctx, s.DB, id, s.Timeout)
		if e != nil {
			return nil, e
		}
		cached = s.Cache.Get(ctx, db.Key{ID: id, Version: version})
	}
	result, e := read(ctx, s, func(r db.Store) (any, error) {
		switch kind {
		case "category":
			cs, e := r.Categories()
			if e != nil {
				return nil, e
			}
			tree := db.Tree(cs)
			items := []db.Category{}
			for _, c := range cs {
				if !f.Admin {
					_, enabled, e := domain.Chain(tree, c.ID)
					if e != nil || !enabled {
						continue
					}
				}
				if id == c.ID {
					return c, nil
				}
				items = append(items, c)
			}
			if id != 0 {
				return nil, domain.Missing
			}
			return map[string]any{"items": items}, nil
		case "products":
			return r.List(f)
		case "product":
			return r.Detail(id, f.Admin, cached)
		case "sku":
			return r.SKU(id, f.Admin)
		case "skus":
			return r.SKUPage(id, f)
		default:
			return nil, domain.Invalid
		}
	})
	if e == nil && kind == "product" && !f.Admin {
		p := result.(db.Product)
		if cached == nil || p.Version != cached.Version {
			s.Cache.Put(ctx, p.Summary)
		}
	}
	return result, e
}
func New(ctx context.Context, conn *sql.DB, timeout time.Duration, c db.Cache) (*Service, error) {
	if conn == nil || timeout <= 0 || c.Client == nil || c.Prefix == "" || c.Warn == nil {
		return nil, errors.New("invalid product dependencies")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var n int
	if e := conn.QueryRowContext(ctx, `SELECT l.id FROM product_tree_lock l LEFT JOIN product_category c ON 0 LEFT JOIN product_spu p ON 0 AND p.cache_version=0 LEFT JOIN product_sku s ON 0 LEFT JOIN product_spu_image i ON 0 WHERE l.id=1`).Scan(&n); e != nil {
		return nil, e
	}
	return &Service{conn, timeout, c}, nil
}
