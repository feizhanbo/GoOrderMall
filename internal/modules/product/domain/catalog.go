package domain

import (
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"
)

var (
	Invalid = errors.New("invalid product input")
	State   = errors.New("invalid product state")
	Missing = errors.New("product resource missing")
)

type Category struct {
	Parent *uint64 `json:"parent_id,string"`
	Code   string  `json:"category_code"`
	Name   string  `json:"name"`
	Sort   int32   `json:"sort_order"`
	Status string  `json:"status"`
}
type Info struct {
	Category    uint64   `json:"category_id,string"`
	Name        string   `json:"name"`
	Subtitle    *string  `json:"subtitle"`
	Description *string  `json:"description"`
	Images      []string `json:"images"`
}
type Variant struct {
	Code       string            `json:"sku_code"`
	Name       string            `json:"sku_name"`
	Attributes map[string]string `json:"attributes"`
	Sale       uint64            `json:"sale_price"`
	Market     uint64            `json:"market_price"`
	Currency   string            `json:"currency"`
	Weight     *uint32           `json:"weight_gram"`
	Status     string            `json:"status"`
}

func Text(s string, n int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= n
}
func status(s string) bool { return s == "ENABLED" || s == "DISABLED" }
func (c Category) Valid() bool {
	return (c.Parent == nil || *c.Parent > 0) && Text(c.Code, 64) && Text(c.Name, 128) && status(c.Status)
}
func (s Variant) Valid() bool {
	for _, v := range s.Attributes {
		if !Text(v, 255) {
			return false
		}
	}
	return Text(s.Code, 64) && Text(s.Name, 255) && s.Sale > 0 && s.Currency == "CNY" && status(s.Status)
}
func (p Info) Valid() bool {
	if p.Category == 0 || !Text(p.Name, 255) || p.Subtitle != nil && !Text(*p.Subtitle, 512) || p.Description != nil && len(*p.Description) > 65535 || p.Images == nil || len(p.Images) > 9 {
		return false
	}
	for _, v := range p.Images {
		u, e := url.Parse(v)
		if e != nil || !strings.HasPrefix(v, "https://") || u.Hostname() == "" || !Text(v, 512) || strings.ContainsAny(v, " \\") {
			return false
		}
	}
	return true
}
func (c Category) ParentID() uint64 {
	if c.Parent != nil {
		return *c.Parent
	}
	return 0
}

// Chain checks the entire ancestor path, including after a subtree move.
func Chain(tree map[uint64]Category, id uint64) (level int, enabled bool, err error) {
	enabled = true
	for id != 0 {
		c, ok := tree[id]
		if !ok {
			return 0, false, Missing
		}
		level++
		if level > 3 {
			return 0, false, State
		}
		enabled = enabled && c.Status == "ENABLED"
		id = c.ParentID()
	}
	return
}
func Transition(current string, publish, enabled bool) (string, error) {
	if current != "ON_SALE" && current != "DRAFT" {
		return "", State
	}
	if !publish {
		return "DRAFT", nil
	}
	if current != "ON_SALE" && !enabled {
		return "", State
	}
	return "ON_SALE", nil
}
