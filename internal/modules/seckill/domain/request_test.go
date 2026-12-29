package domain

import (
	"math"
	"ordersys/internal/modules/seckill/api"
	"testing"
	"time"
)

func TestAdmissionBoundaries(t *testing.T) {
	var w api.Window
	w.Start.Time = time.UnixMilli(10)
	w.End.Time = time.UnixMilli(20)
	a := api.Activity{Window: w, Published: true}
	v := api.Session{Window: w, Epoch: 1, Version: 1, Enabled: true}
	x := api.Item{SKU: 1, Price: math.MaxUint64}
	r := api.Request{Submit: api.Submit{Version: 1, Quantity: 1}, Epoch: 1, Price: x.Price}
	check := func(ms int64, want string) {
		t.Helper()
		if got := Admission(a, v, x, r, time.UnixMilli(ms)); got != want {
			t.Fatalf("%d got %s want %s", ms, got, want)
		}
	}
	check(9, "SECKILL_NOT_STARTED")
	check(10, "")
	check(19, "")
	check(20, "SECKILL_ENDED")
	r.Quantity = 2
	check(12, "AMOUNT_OVERFLOW")
	v.Epoch++
	check(12, "SECKILL_VERSION_CONFLICT")
	a.Status = "DISABLED"
	check(12, "SECKILL_ENDED")
}
