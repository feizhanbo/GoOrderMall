package domain

import (
	"errors"
	"math"
	"ordersys/internal/shared/contract"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Fault struct {
	Code    string
	Details map[string]any
}

func (f *Fault) Error() string { return f.Code }
func Fail(code string) error   { return &Fault{code, nil} }

var Invalid = Fail("VALIDATION_ERROR")

type Buy struct {
	SKU      uint64 `json:"sku_id,string"`
	Quantity uint64 `json:"quantity"`
}
type Request struct {
	Address uint64   `json:"address_id,string"`
	Quote   string   `json:"quote_id"`
	Type    string   `json:"order_type"`
	Remark  string   `json:"remark"`
	Points  uint64   `json:"points_to_use"`
	Items   []Buy    `json:"items"`
	Cart    []string `json:"cart_item_ids"`
}

func ID(x string) uint64 {
	n, e := strconv.ParseUint(x, 10, 64)
	if e != nil || strconv.FormatUint(n, 10) != x {
		return 0
	}
	return n
}
func (r *Request) Normalize(create bool) error {
	if r.Address == 0 || (r.Items == nil) == (r.Cart == nil) || len(r.Items)+len(r.Cart) < 1 || len(r.Items)+len(r.Cart) > 200 {
		return Invalid
	}
	if create && (r.Type != "NORMAL" || strings.TrimSpace(r.Quote) == "" || utf8.RuneCountInString(r.Quote) > 64 || utf8.RuneCountInString(r.Remark) > 500 || r.Remark != "" && strings.TrimSpace(r.Remark) == "") {
		return Invalid
	}
	if r.Cart != nil {
		r.Cart = append([]string{}, r.Cart...)
	}
	if r.Items != nil {
		r.Items = append([]Buy{}, r.Items...)
	}
	sort.Slice(r.Cart, func(i, j int) bool { return ID(r.Cart[i]) < ID(r.Cart[j]) })
	for i, x := range r.Cart {
		if ID(x) == 0 || i > 0 && x == r.Cart[i-1] {
			return Invalid
		}
	}
	sort.Slice(r.Items, func(i, j int) bool { return r.Items[i].SKU < r.Items[j].SKU })
	for i, x := range r.Items {
		if x.SKU == 0 || x.Quantity < 1 || x.Quantity > 999 || i > 0 && x.SKU == r.Items[i-1].SKU {
			return Invalid
		}
	}
	return nil
}

type Line struct {
	Buy
	Price uint64 `json:"unit_price"`
	Goods uint64 `json:"goods_amount"`
}
type Snapshot struct {
	Deduction uint64
	Line
	CartID, Version, Product           uint64
	SPUNo, SKUNo, ProductName, SKUName string
	Image                              *string
}
type Amount struct {
	Used     uint64 `json:"points_used,omitempty"`
	Pending  bool   `json:"points_pending,omitempty"`
	Goods    uint64 `json:"goods_amount"`
	Discount uint64 `json:"discount_amount"`
	Points   uint64 `json:"points_deduct_amount"`
	Freight  uint64 `json:"freight_amount"`
	Payable  uint64 `json:"payable_amount"`
	Currency string `json:"currency"`
}
type Quote struct {
	Amount
	ID      string             `json:"quote_id"`
	Expires contract.Timestamp `json:"expires_at"`
	Items   []Line             `json:"items"`
}

func Price(items []Snapshot) (Quote, error) {
	q := Quote{Amount: Amount{Currency: "CNY"}}
	for i := range items {
		x := &items[i]
		if x.Price == 0 || x.Quantity == 0 {
			return Quote{}, Fail("INVALID_TRADE")
		}
		if x.Price > (math.MaxUint64-q.Goods)/x.Quantity {
			return Quote{}, Fail("AMOUNT_OVERFLOW")
		}
		x.Goods = x.Price * x.Quantity
		q.Goods += x.Goods
		q.Items = append(q.Items, x.Line)
	}
	if q.Goods == 0 {
		return Quote{}, Invalid
	}
	q.Payable = q.Goods
	return q, nil
}
func Compare(old, now []Snapshot) error {
	if len(old) != len(now) {
		return Fail("QUOTE_MISMATCH")
	}
	up := false
	for i, x := range old {
		v := now[i]
		if x.Buy != v.Buy || x.CartID != v.CartID || x.Version != v.Version {
			return Fail("QUOTE_MISMATCH")
		}
		up = up || v.Price > x.Price
	}
	if up {
		return Fail("PRICE_INCREASED")
	}
	return nil
}

type Address struct {
	ID        contract.ID `json:"address_id"`
	Recipient string      `json:"recipient"`
	Phone     string      `json:"phone"`
	Address   string      `json:"address"`
}
type State struct {
	Closed         *contract.Timestamp `json:"closed_at,omitempty"`
	RefundStatus   string              `json:"refund_status,omitempty"`
	PaidAt         *contract.Timestamp `json:"paid_at,omitempty"`
	RefundDeadline *contract.Timestamp `json:"refund_deadline,omitempty"`
	No             string              `json:"order_no"`
	Status         string              `json:"status"`
	Created        contract.Timestamp  `json:"created_at"`
	Deadline       *contract.Timestamp `json:"payment_deadline,omitempty"`
	Failure        string              `json:"create_failure_code,omitempty"`
}
type Summary struct {
	State
	Amount
	Type      string `json:"order_type"`
	Paid      uint64 `json:"paid_amount"`
	Refunded  uint64 `json:"refunded_amount"`
	Refunding uint64 `json:"refunding_amount"`
}
type Item struct {
	Line
	ID        uint64  `json:"order_item_id,string"`
	Product   string  `json:"product_name"`
	Name      string  `json:"sku_name"`
	Image     *string `json:"image,omitempty"`
	Refunded  uint64  `json:"refunded_qty"`
	Refunding uint64  `json:"refunding_qty"`
}
type Detail struct {
	Summary
	Address Address `json:"address_snapshot"`
	Items   []Item  `json:"items"`
}
type Filter struct {
	Page, Size             uint64
	Status, From, To, Type string
}

var ErrUncertain = errors.New("order result uncertain")
