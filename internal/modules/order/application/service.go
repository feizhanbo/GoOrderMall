package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	cart "ordersys/internal/modules/cart/api"
	"ordersys/internal/modules/order/domain"
	product "ordersys/internal/modules/product/api"
	risk "ordersys/internal/modules/risk/api"
	user "ordersys/internal/modules/user/api"
	"sort"
	"strconv"
	"strings"
)

type Service struct {
	Recovery
	Users interface {
		GetAddressSnapshot(context.Context, uint64, uint64) (user.AddressSnapshot, error)
	}
	Products product.Service
	Carts    cart.Service
	Risks    risk.Service
	Log      interface {
		Log(string, string, map[string]any)
	}
}

func (s Service) price(ctx context.Context, uid uint64, r domain.Request) (domain.Address, []domain.Snapshot, domain.Quote, error) {
	var addr domain.Address
	var q domain.Quote
	a, e := s.Users.GetAddressSnapshot(ctx, uid, r.Address)
	if e != nil {
		return addr, nil, q, e
	}
	addr = domain.Address{ID: a.ID, Recipient: a.RecipientName, Phone: a.Phone, Address: strings.Join([]string{a.Province, a.City, a.District, a.Detail}, " ")}
	var items []domain.Snapshot
	if r.Cart != nil {
		ids := make([]uint64, len(r.Cart))
		for i, x := range r.Cart {
			ids[i] = domain.ID(x)
		}
		lines, e := s.Carts.GetSelection(ctx, uid, ids)
		if e != nil {
			if errors.Is(e, cart.ErrMissing) {
				e = domain.Fail("RESOURCE_NOT_FOUND")
			}
			return addr, nil, q, e
		}
		for _, x := range lines {
			items = append(items, domain.Snapshot{CartID: x.ID, Version: x.Version, Line: domain.Line{Buy: domain.Buy{SKU: x.SKUID, Quantity: uint64(x.Quantity)}}})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].SKU < items[j].SKU })
	} else {
		for _, x := range r.Items {
			items = append(items, domain.Snapshot{Line: domain.Line{Buy: x}})
		}
	}
	ids := make([]uint64, len(items))
	for i, x := range items {
		ids[i] = x.SKU
		if i > 0 && ids[i-1] == x.SKU {
			return addr, nil, q, domain.Invalid
		}
	}
	views, e := s.Products.GetSKUViews(ctx, ids, true)
	if e != nil {
		return addr, nil, q, e
	}
	for i := range items {
		x := &items[i]
		v, ok := views[x.SKU]
		if !ok || !v.Available {
			return addr, nil, q, domain.Fail("SKU_NOT_AVAILABLE")
		}
		if v.Currency != "CNY" {
			return addr, nil, q, domain.Fail("INVALID_TRADE")
		}
		x.Product = v.ProductID
		x.SPUNo = v.SPUNo
		x.SKUNo = v.SKUNo
		x.ProductName = v.ProductName
		x.SKUName = v.SKUName
		x.Price = v.SalePrice
		x.Image = v.MainImage
	}
	q, e = domain.Price(items)
	if e == nil {
		e = domain.Deduct(&q, items, r.Points)
	}
	if e != nil && s.Log != nil {
		s.Log.Log("error", "order amount invalid", map[string]any{"code": e.Error(), "user_id": uid})
	}
	return addr, items, q, e
}
func (s Service) Preview(ctx context.Context, uid uint64, r domain.Request) (domain.Quote, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	if e := r.Normalize(false); e != nil {
		return domain.Quote{}, e
	}
	_, items, q, e := s.price(ctx, uid, r)
	if e != nil {
		return q, e
	}
	return s.Issue(ctx, uid, r, items, q)
}
func result(m domain.Summary, fresh bool) (domain.Summary, int, error) {
	if m.No == "" || m.Status == "" {
		return domain.Summary{}, 0, domain.ErrUncertain
	}
	if m.Status == "CREATE_FAILED" {
		return m, 409, &domain.Fault{Code: m.Failure, Details: map[string]any{"order_no": m.No}}
	}
	if m.Status == "CREATING" {
		return m, 202, nil
	}
	if fresh {
		return m, 201, nil
	}
	return m, 200, nil
}
func (s Service) Submit(ctx context.Context, in risk.Input, key string, r domain.Request) (domain.Summary, int, error) {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	var zero domain.Summary
	if e := r.Normalize(true); e != nil {
		return zero, 0, e
	}
	d, e := digest(r)
	if e != nil {
		return zero, 0, e
	}

	uid := in.UserID
	replay := func() (domain.Summary, error) { return s.Replay(ctx, uid, key, d[:]) }
	m, e := replay()
	if e == nil {
		return result(m, false)
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return zero, 0, e
	}
	addr, xs, q, e := s.price(ctx, uid, r)
	if e == nil {
		in.Scene = "ORDER_CREATE"
		in.Realm = "USER"
		var decision risk.Decision
		decision, e = s.Risks.Check(ctx, in)
		if e != nil {
			return zero, 0, e
		}
		if !decision.Allowed() {
			return zero, 0, domain.Fail(decision.Code)
		}
		m, e = s.Anchor(ctx, uid, key, in.TraceID, d[:], r, xs, addr, q)
	}
	if e != nil {
		if old, err := replay(); err == nil {
			return result(old, false)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return zero, 0, err
		}
		var f *domain.Fault
		if errors.As(e, &f) && f.Code == "PRICE_INCREASED" {
			fresh, err := s.Issue(ctx, uid, r, xs, q)
			if err != nil {
				return zero, 0, err
			}
			return zero, 409, &domain.Fault{Code: f.Code, Details: map[string]any{"quote": fresh}}
		}
		return zero, 0, e
	}
	done, e := s.Resume(ctx, m.No, in.TraceID)
	if e != nil {
		if s.Log != nil {
			s.Log.Log("warn", "order awaits recovery", map[string]any{"order_no": m.No, "request_id": in.RequestID})
		}
		return result(m, false)
	}
	return result(done, true)
}

// Normalize has sorted the IDs. JSON maps sort keys at both levels.
func digest(r domain.Request) ([32]byte, error) {
	body := map[string]any{"address_id": strconv.FormatUint(r.Address, 10), "quote_id": r.Quote, "order_type": r.Type, "points_to_use": r.Points}
	if r.Remark != "" {
		body["remark"] = r.Remark
	}
	if r.Cart != nil {
		body["cart_item_ids"] = r.Cart
	} else {
		lines := make([]map[string]any, len(r.Items))
		for i, x := range r.Items {
			lines[i] = map[string]any{"sku_id": strconv.FormatUint(x.SKU, 10), "quantity": x.Quantity}
		}
		body["items"] = lines
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(map[string]any{"path": "/api/v1/orders", "body": body}); e != nil {
		return [32]byte{}, e
	}
	return sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte{'\n'})), nil
}
