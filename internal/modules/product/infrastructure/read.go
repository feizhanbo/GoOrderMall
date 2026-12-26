package infrastructure

import (
	"fmt"
	"ordersys/internal/modules/product/api"
	"ordersys/internal/modules/product/domain"
	"strings"
)

// The same three-level predicate drives detail, list, ordering and trusted snapshots.
const chain = ` LEFT JOIN product_category c ON c.id=p.category_id
 LEFT JOIN product_category a ON a.id=c.parent_id
 LEFT JOIN product_category b ON b.id=a.parent_id `
const visible = `p.status='ON_SALE' AND c.deleted_at IS NULL AND c.status='ENABLED'
 AND (c.parent_id=0 OR (a.deleted_at IS NULL AND a.status='ENABLED'
 AND (a.parent_id=0 OR (b.deleted_at IS NULL AND b.status='ENABLED' AND b.parent_id=0))))`
const available = visible + " AND s.status='ENABLED'"
const fields = "p.id,p.spu_no,p.category_id,p.product_name,p.subtitle,p.description,p.status,p.cache_version"

func scanProduct(r scanner) (Summary, error) {
	var v Summary
	e := r.Scan(&v.ID, &v.No, &v.Category, &v.Name, &v.Subtitle, &v.Description, &v.Status, &v.Version)
	v.Images = []string{}
	return v, e
}
func (s Store) images(items []Summary) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]any, len(items))
	m := map[uint64]*Summary{}
	for i := range items {
		ids[i] = items[i].ID
		m[items[i].ID] = &items[i]
	}
	rows, e := s.Tx.QueryContext(s.Ctx, "SELECT spu_id,url FROM product_spu_image WHERE spu_id IN ("+placeholders(len(ids))+") ORDER BY spu_id,position", ids...)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		var u string
		if e = rows.Scan(&id, &u); e != nil {
			return e
		}
		m[id].Images = append(m[id].Images, u)
	}
	return rows.Err()
}
func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
func (s Store) Detail(id uint64, admin bool, cached *Summary) (Product, error) {
	var p Product
	from := " FROM product_spu p " + chain + " WHERE p.id=? AND p.deleted_at IS NULL"
	if !admin {
		from += " AND " + visible
	}
	if cached != nil {
		var version uint64
		if e := s.Tx.QueryRowContext(s.Ctx, "SELECT p.cache_version"+from, id).Scan(&version); e != nil {
			return p, e
		}
		if cached.Version == version {
			p.Summary = *cached
		}
	}
	if p.ID == 0 {
		v, e := scanProduct(s.Tx.QueryRowContext(s.Ctx, "SELECT "+fields+from, id))
		if e != nil {
			return p, e
		}
		list := []Summary{v}
		if e = s.images(list); e != nil {
			return p, e
		}
		p.Summary = list[0]
	}
	var e error
	p.SKUs, e = s.SKUs(id, !admin, "")
	if e == nil && !admin && len(p.SKUs) == 0 {
		return p, domain.Missing
	}
	return p, e
}
func (f Filter) limit(total uint64) string {
	if total == 0 || f.Page-1 > (total-1)/f.Size {
		return " LIMIT 0"
	}
	return fmt.Sprintf(" LIMIT %d OFFSET %d", f.Size, (f.Page-1)*f.Size)
}
func (s Store) SKUPage(id uint64, f Filter) (Page[SKU], error) {
	p := Page[SKU]{Page: f.Page, Size: f.Size}
	e := s.Tx.QueryRowContext(s.Ctx, "SELECT COUNT(s.id) FROM product_spu p LEFT JOIN product_sku s ON p.id=s.spu_id AND s.deleted_at IS NULL WHERE p.id=? AND p.deleted_at IS NULL GROUP BY p.id", id).Scan(&p.Total)
	if e == nil {
		p.Items, e = s.SKUs(id, false, f.limit(p.Total))
	}
	return p, e
}
func (s Store) List(f Filter) (Page[Summary], error) {
	p := Page[Summary]{Page: f.Page, Size: f.Size, Items: []Summary{}}
	from := " FROM product_spu p " + chain + ` LEFT JOIN (SELECT spu_id,MIN(sale_price) price FROM product_sku WHERE status='ENABLED' AND deleted_at IS NULL GROUP BY spu_id) prices ON prices.spu_id=p.id WHERE p.deleted_at IS NULL`
	var args []any
	if !f.Admin {
		from += " AND " + visible + " AND prices.price IS NOT NULL"
	}
	if f.Category != 0 {
		from += " AND p.category_id=?"
		args = append(args, f.Category)
	}
	if f.Keyword != "" {
		from += " AND LOCATE(?,p.product_name)>0"
		args = append(args, f.Keyword)
	}
	if f.Status != "" {
		from += " AND p.status=?"
		args = append(args, f.Status)
	}
	order := "p.created_at DESC,p.id DESC"
	if f.Sort == "price_asc" || f.Sort == "price_desc" {
		price := "IF(" + visible + ",prices.price,NULL)"
		dir := " ASC"
		if f.Sort == "price_desc" {
			dir = " DESC"
		}
		order = price + " IS NULL," + price + dir + ",p.id ASC"
	}
	if e := s.Tx.QueryRowContext(s.Ctx, "SELECT COUNT(*)"+from, args...).Scan(&p.Total); e != nil {
		return p, e
	}
	rows, e := s.Tx.QueryContext(s.Ctx, "SELECT "+fields+from+" ORDER BY "+order+f.limit(p.Total), args...)
	if e != nil {
		return p, e
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanProduct(rows)
		if e != nil {
			return p, e
		}
		p.Items = append(p.Items, v)
	}
	if e = rows.Err(); e != nil {
		return p, e
	}
	e = s.images(p.Items)
	return p, e
}
func (s Store) Views(ids []uint64, all bool) (map[uint64]api.SKUView, error) {
	out := map[uint64]api.SKUView{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	q := "SELECT " + skuFields + ",p.spu_no,p.product_name,p.main_image,p.category_id,p.status,p.subtitle,p.description,IF(" + available + ",1,0) FROM product_sku s JOIN product_spu p ON s.spu_id=p.id " + chain + " WHERE p.deleted_at IS NULL AND s.deleted_at IS NULL AND s.id IN (" + placeholders(len(ids)) + ")"
	rows, e := s.Tx.QueryContext(s.Ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var v api.SKUView
		u, e := scanSKU(rows, &v.SPUNo, &v.ProductName, &v.MainImage, &v.CategoryID, &v.ProductStatus, &v.Subtitle, &v.Description, &v.Available)
		if e != nil {
			return nil, e
		}
		if all || v.Available {
			v.ProductID = u.ProductID
			v.SKUID = u.ID
			v.SKUNo = u.No
			v.SKUCode, v.SKUStatus, v.MarketPrice, v.WeightGram = u.Code, u.Status, u.Market, u.Weight
			v.SKUName = u.Name
			v.Attributes = u.Attributes
			v.SalePrice = u.Sale
			v.Currency = u.Currency
			out[u.ID] = v
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	// Load ordered images once per distinct SPU in the same read snapshot.
	index := map[uint64]int{}
	products := []Summary{}
	for _, v := range out {
		if _, ok := index[v.ProductID]; !ok {
			index[v.ProductID] = len(products)
			products = append(products, Summary{ID: v.ProductID, Info: domain.Info{Images: []string{}}})
		}
	}
	if e = s.images(products); e != nil {
		return nil, e
	}
	for id, v := range out {
		v.Images = products[index[v.ProductID]].Images
		out[id] = v
	}
	return out, nil
}
