package domain

import (
	"math"
	"ordersys/internal/modules/seckill/api"
	"strings"
	"time"
	"unicode/utf8"
)

func ValidText(v string, n int) bool {
	return strings.TrimSpace(v) != "" && utf8.ValidString(v) && utf8.RuneCountInString(v) <= n
}

func ValidateCommand(op string, c api.Command) error {
	if !ValidText(c.Reason, 500) {
		return api.ErrInvalid
	}
	if op != api.Create && (c.ActivityID == 0 || c.Version == 0) {
		return api.ErrInvalid
	}
	switch op {
	case api.Publish, api.Disable:
		return nil
	case api.Create, api.Edit:
		if !ValidText(c.Name, 128) || op == api.Create && !Number(c.ActivityNo) {
			return api.ErrInvalid
		}
	case api.AddSession:
		if !Number(c.SessionNo) || len(c.Items) == 0 {
			return api.ErrInvalid
		}
		seen := map[uint64]bool{}
		for _, x := range c.Items {
			if x.SKU == 0 || seen[x.SKU] || x.Price == 0 || x.Quantity == 0 || x.Limit == 0 {
				return api.ErrInvalid
			}
			seen[x.SKU] = true
			n := uint64(x.Limit)
			if n > 999 {
				n = 999
			}
			if n > x.Quantity {
				n = x.Quantity
			}
			if x.Price > math.MaxUint64/n {
				return api.ErrAmount
			}
		}
	default:
		return api.ErrInvalid
	}
	if c.Start.Year() < 1000 || c.End.Year() > 9999 || !c.End.After(c.Start.Time) {
		return api.ErrInvalid
	}
	return nil
}
func Contains(outer, inner api.Window) bool {
	return !inner.Start.Before(outer.Start.Time) && !inner.End.After(outer.End.Time)
}
func State(w api.Window, now time.Time) string {
	if now.Before(w.Start.Time) {
		return "PENDING"
	}
	if !now.Before(w.End.Time) {
		return "CLOSED"
	}
	return "OPEN"
}
