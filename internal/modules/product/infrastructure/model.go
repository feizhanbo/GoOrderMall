package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/product/domain"
)

type Category struct {
	domain.Category
	ID    uint64 `json:"category_id,string"`
	Level int    `json:"level"`
}
type Summary struct {
	domain.Info
	ID      uint64 `json:"product_id,string"`
	No      string `json:"spu_no"`
	Status  string `json:"status"`
	Version uint64 `json:"-"`
}
type Product struct {
	Summary
	SKUs []SKU `json:"skus"`
}
type SKU struct {
	domain.Variant
	ID        uint64 `json:"sku_id,string"`
	ProductID uint64 `json:"product_id,string"`
	No        string `json:"sku_no"`
}
type Page[T any] struct {
	Items []T    `json:"items"`
	Page  uint64 `json:"page"`
	Size  uint64 `json:"page_size"`
	Total uint64 `json:"total"`
}
type Filter struct {
	Admin                 bool
	Page, Size, Category  uint64
	Keyword, Sort, Status string
}
type Store struct {
	Ctx context.Context
	Tx  *sql.Tx
}

func (s Store) Categories() (out []Category, err error) {
	rows, e := s.Tx.QueryContext(s.Ctx, "SELECT id,NULLIF(parent_id,0),category_code,category_name,sort_order,status,level FROM product_category WHERE deleted_at IS NULL ORDER BY sort_order,id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out = []Category{}
	for rows.Next() {
		var c Category
		if e = rows.Scan(&c.ID, &c.Parent, &c.Code, &c.Name, &c.Sort, &c.Status, &c.Level); e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func Tree(cs []Category) map[uint64]domain.Category {
	m := make(map[uint64]domain.Category, len(cs))
	for _, c := range cs {
		m[c.ID] = c.Category
	}
	return m
}

const skuFields = "s.id,s.spu_id,s.sku_no,s.sku_code,s.sku_name,s.attributes,s.sale_price,s.market_price,s.currency_code,s.weight_gram,s.status"

type scanner interface{ Scan(...any) error }

func scanSKU(r scanner, extra ...any) (SKU, error) {
	var v SKU
	var raw []byte
	fields := []any{&v.ID, &v.ProductID, &v.No, &v.Code, &v.Name, &raw, &v.Sale, &v.Market, &v.Currency, &v.Weight, &v.Status}
	if e := r.Scan(append(fields, extra...)...); e != nil {
		return v, e
	}
	if raw != nil {
		if e := json.Unmarshal(raw, &v.Attributes); e != nil {
			return v, e
		}
	}
	return v, nil
}
func (s Store) SKUs(id uint64, public bool, limit string) ([]SKU, error) {
	q := "SELECT " + skuFields + " FROM product_sku s WHERE s.spu_id=? AND s.deleted_at IS NULL"
	if public {
		q += " AND s.status='ENABLED'"
	}
	rows, e := s.Tx.QueryContext(s.Ctx, q+" ORDER BY s.id"+limit, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []SKU{}
	for rows.Next() {
		v, e := scanSKU(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s Store) SKU(id uint64, admin bool) (SKU, error) {
	q := "SELECT " + skuFields + " FROM product_sku s JOIN product_spu p ON p.id=s.spu_id " + chain + " WHERE s.id=? AND s.deleted_at IS NULL AND p.deleted_at IS NULL"
	if !admin {
		q += " AND " + available
	}
	return scanSKU(s.Tx.QueryRowContext(s.Ctx, q, id))
}
func one(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("unexpected affected product rows")
	}
	return nil
}
