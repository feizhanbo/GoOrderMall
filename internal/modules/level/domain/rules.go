package domain

import (
	"math"
	"ordersys/internal/modules/level/api"
	"strings"
	"unicode/utf8"
)

func Valid(rs []api.Rule) bool {
	if len(rs) != 4 || rs[0].Minimum != 0 {
		return false
	}
	for i, code := range []string{"BASIC", "SILVER", "GOLD", "PLATINUM"} {
		r := rs[i]
		if r.Code != code || strings.TrimSpace(r.Name) == "" || !utf8.ValidString(r.Name) || utf8.RuneCountInString(r.Name) > 64 || r.Weight == 0 || r.Minimum > math.MaxUint64/100 || i > 0 && r.Minimum <= rs[i-1].Minimum {
			return false
		}
	}
	return true
}
func Match(v api.Rules, cents uint64) api.Snapshot {
	x := api.Snapshot{Version: v.Version, Amount: cents, Points: cents / 100}
	for _, r := range v.Rules {
		if r.Minimum > x.Points {
			x.Next = &api.Next{Code: r.Code, Name: r.Name, Required: r.Minimum * 100, Remaining: r.Minimum*100 - cents}
			break
		}
		x.Rule = r
	}
	return x
}
