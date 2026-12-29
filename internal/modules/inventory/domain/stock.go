package domain

import (
	"math"
	"ordersys/internal/modules/inventory/api"
	"strings"
	"unicode/utf8"
)

const (
	Adjust  = "ADJUST"
	Reserve = "RESERVE"
	Confirm = "CONFIRM"
	Release = "RELEASE"
)

func Number(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= 64
}
func Balanced(s api.Stock) bool {
	n := s.Total
	for _, v := range []uint64{s.Available, s.Reserved, s.Locked, s.Sold} {
		if v > n {
			return false
		}
		n -= v
	}
	return n == 0
}

// Move conserves stock using subtraction bounds, including a MinInt64 adjustment.
func Move(s api.Stock, op string, delta int64) (api.Stock, error) {
	if !Balanced(s) || delta == 0 || (op != Adjust && (delta < 1 || (delta > 999 && op != LockStock && op != UnlockStock))) {
		return s, api.ErrInvalid
	}
	n := uint64(delta)
	switch op {
	case Adjust:
		if delta < 0 {
			n = uint64(-(delta + 1)) + 1
			if s.Available < n {
				return s, api.ErrInsufficient
			}
			s.Total -= n
			s.Available -= n
		} else {
			if n > math.MaxUint64-s.Total {
				return s, api.ErrOverflow
			}
			s.Total += n
			s.Available += n
		}
	case LockStock:
		if s.Available < n {
			return s, api.ErrInsufficient
		}
		s.Available -= n
		s.Locked += n
	case UnlockStock, SellStock:
		if s.Locked < n {
			return s, api.ErrInsufficient
		}
		s.Locked -= n
		if op == UnlockStock {
			s.Available += n
		} else {
			s.Sold += n
		}
	case Reserve:
		if s.Available < n {
			return s, api.ErrInsufficient
		}
		s.Available -= n
		s.Reserved += n
	case Confirm, Release:
		if s.Reserved < n {
			return s, api.ErrTerminal
		}
		s.Reserved -= n
		if op == Confirm {
			s.Sold += n
		} else {
			s.Available += n
		}
	default:
		return s, api.ErrInvalid
	}
	return s, nil
}
