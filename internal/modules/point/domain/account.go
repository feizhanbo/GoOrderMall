package domain

import (
	"math"
	"ordersys/internal/modules/point/api"
)

func Move(a api.Account, action string, n int64) (api.Account, error) {
	if n <= 0 || a.Available < 0 || a.Frozen < 0 || a.Spent < 0 || a.Earned < a.Spent || a.Earned-a.Spent-a.Frozen != a.Available {
		return a, api.ErrInvalid
	}
	switch action {
	case "FREEZE":
		if a.Available < n {
			return a, api.ErrInsufficient
		}
		a.Available -= n
		a.Frozen += n
	case "CONSUME", "RELEASE":
		if a.Frozen < n {
			return a, api.ErrConflict
		}
		a.Frozen -= n
		if action == "CONSUME" {
			a.Spent += n
		} else {
			a.Available += n
		}
	case "GRANT":
		if n > math.MaxInt64-a.Earned {
			return a, api.ErrOverflow
		}
		a.Available += n
		a.Earned += n
	default:
		return a, api.ErrInvalid
	}
	return a, nil
}
