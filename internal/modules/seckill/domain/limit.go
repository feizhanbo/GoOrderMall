package domain

import (
	"ordersys/internal/modules/seckill/api"
	"strings"
	"unicode/utf8"
)

func Number(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 64
}
func ValidKey(k api.LimitKey) bool { return k.SessionID != 0 && k.SKU != 0 && k.UserID != 0 }
func Validate(h api.Hold) error {
	if !ValidKey(h.LimitKey) || !Number(h.RequestNo) || h.Quantity == 0 || h.Quantity > 999 || h.Limit == 0 {
		return api.ErrInvalid
	}
	if h.Quantity > h.Limit {
		return api.ErrExceeded
	}
	return nil
}
func Apply(b api.Balance, n uint32, target string) (api.Balance, error) {
	if n == 0 || n > 999 || b.Purchased > b.Limit || b.Reserved > b.Limit-b.Purchased {
		return b, api.ErrInvalid
	}
	switch target {
	case api.Held:
		if n > b.Limit-b.Purchased-b.Reserved {
			return b, api.ErrExceeded
		}
		b.Reserved += n
	case api.Purchased, api.Released:
		if n > b.Reserved {
			return b, api.ErrInvalid
		}
		b.Reserved -= n
		if target == api.Purchased {
			b.Purchased += n
		}
	default:
		return b, api.ErrInvalid
	}
	return b, nil
}
