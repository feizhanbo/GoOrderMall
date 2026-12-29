package domain

import (
	"math"
	"ordersys/internal/modules/seckill/api"
	"time"
)

func Admission(a api.Activity, v api.Session, x api.Item, r api.Request, now time.Time) string {
	if a.Status == "DISABLED" || v.Status == "DISABLED" || !now.Before(v.End.Time) || !now.Before(a.End.Time) {
		return "SECKILL_ENDED"
	}
	if !a.Published || !v.Enabled {
		return "SECKILL_STATE_CONFLICT"
	}
	if now.Before(v.Start.Time) || now.Before(a.Start.Time) {
		return "SECKILL_NOT_STARTED"
	}
	if v.Version != r.Version || r.Epoch != v.Epoch {
		return "SECKILL_VERSION_CONFLICT"
	}
	if x.SKU == 0 || x.Price == 0 || x.Price != r.Price {
		return "SKU_NOT_AVAILABLE"
	}
	if r.Quantity == 0 || r.Quantity > 999 {
		return "VALIDATION_ERROR"
	}
	if x.Price > math.MaxUint64/uint64(r.Quantity) {
		return "AMOUNT_OVERFLOW"
	}
	return ""
}
