package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Guard must run before the first snapshot read. SKU edits also lock their
// owning SPU so publishing cannot race the last enabled variant.
func (s Store) Guard(tree bool, product, sku uint64) error {
	var id uint64
	if tree {
		lock := " FOR UPDATE"
		if product != 0 {
			lock = " FOR SHARE"
		}
		if e := s.Tx.QueryRowContext(s.Ctx, "SELECT id FROM product_tree_lock WHERE id=1"+lock).Scan(&id); e != nil {
			return errors.New("product tree guard unavailable")
		}
	}
	if sku != 0 {
		return s.Tx.QueryRowContext(s.Ctx, "SELECT p.id FROM product_spu p JOIN product_sku s ON s.spu_id=p.id WHERE s.id=? AND p.deleted_at IS NULL AND s.deleted_at IS NULL FOR UPDATE OF p", sku).Scan(&id)
	}
	if product != 0 {
		return s.Tx.QueryRowContext(s.Ctx, "SELECT id FROM product_spu WHERE id=? AND deleted_at IS NULL FOR UPDATE", product).Scan(&id)
	}
	return nil
}
func inserted(r sql.Result, e error) (uint64, error) {
	if e = one(r, e); e != nil {
		return 0, e
	}
	id, e := r.LastInsertId()
	return uint64(id), e
}
func (s Store) SaveCategory(c *Category, old []Category, levels map[uint64]int) error {
	args := []any{c.ParentID(), c.Code, c.Name, c.Sort, c.Status, c.Level}
	if c.ID == 0 {
		id, e := inserted(s.Tx.ExecContext(s.Ctx, "INSERT INTO product_category(parent_id,category_code,category_name,sort_order,status,level) VALUES(?,?,?,?,?,?)", args...))
		c.ID = id
		return e
	}
	for _, v := range old {
		if v.ID == c.ID {
			if v.Level == c.Level && v.ParentID() == c.ParentID() && v.Name == c.Name && v.Code == c.Code && v.Sort == c.Sort && v.Status == c.Status {
				continue
			}
			if e := one(s.Tx.ExecContext(s.Ctx, "UPDATE product_category SET parent_id=?,category_code=?,category_name=?,sort_order=?,status=?,level=? WHERE id=?", append(args, c.ID)...)); e != nil {
				return e
			}
		} else if levels[v.ID] != v.Level {
			if e := one(s.Tx.ExecContext(s.Ctx, "UPDATE product_category SET level=? WHERE id=?", levels[v.ID], v.ID)); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s Store) SaveProduct(p *Product, replace bool) error {
	var main any
	if len(p.Images) > 0 {
		main = p.Images[0]
	}
	args := []any{p.Category, p.Name, p.Subtitle, p.Description, main, p.Status}
	if p.ID == 0 {
		id, e := inserted(s.Tx.ExecContext(s.Ctx, "INSERT INTO product_spu(category_id,product_name,subtitle,description,main_image,status,spu_no) VALUES(?,?,?,?,?,?,?)", append(args, p.No)...))
		if e != nil {
			return e
		}
		p.ID = id
		p.Version = 1
	} else {
		if e := one(s.Tx.ExecContext(s.Ctx, "UPDATE product_spu SET category_id=?,product_name=?,subtitle=?,description=?,main_image=?,status=?,cache_version=cache_version+1 WHERE id=?", append(args, p.ID)...)); e != nil {
			return e
		}
		p.Version++
		if replace {
			r, e := s.Tx.ExecContext(s.Ctx, "DELETE FROM product_spu_image WHERE spu_id=?", p.ID)
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if e != nil || n > 9 {
				return errors.New("invalid image count")
			}
		}
	}
	if replace {
		for i, u := range p.Images {
			if e := one(s.Tx.ExecContext(s.Ctx, "INSERT INTO product_spu_image(spu_id,position,url) VALUES(?,?,?)", p.ID, i+1, u)); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s Store) SaveSKU(v *SKU) error {
	var attrs any
	if v.Attributes != nil {
		b, e := json.Marshal(v.Attributes)
		if e != nil {
			return e
		}
		attrs = string(b)
	}
	args := []any{v.Code, v.Name, attrs, v.Sale, v.Market, v.Currency, v.Weight, v.Status}
	if v.ID == 0 {
		id, e := inserted(s.Tx.ExecContext(s.Ctx, "INSERT INTO product_sku(sku_code,sku_name,attributes,sale_price,market_price,currency_code,weight_gram,status,sku_no,spu_id) VALUES(?,?,?,?,?,?,?,?,?,?)", append(args, v.No, v.ProductID)...))
		v.ID = id
		return e
	}
	return one(s.Tx.ExecContext(s.Ctx, "UPDATE product_sku SET sku_code=?,sku_name=?,attributes=?,sale_price=?,market_price=?,currency_code=?,weight_gram=?,status=? WHERE id=?", append(args, v.ID)...))
}
func Version(ctx context.Context, conn *sql.DB, id uint64, timeout time.Duration) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var v uint64
	e := conn.QueryRowContext(ctx, "SELECT cache_version FROM product_spu WHERE id=? AND deleted_at IS NULL", id).Scan(&v)
	return v, e
}
func (s Store) RequireCategory(id uint64) error {
	var n uint64
	return s.Tx.QueryRowContext(s.Ctx, "SELECT id FROM product_category WHERE id=? AND deleted_at IS NULL", id).Scan(&n)
}
