package inspection

import (
	order "ordersys/internal/modules/order/api"
	payment "ordersys/internal/modules/payment/api"
	"testing"
)

func TestThresholds(t *testing.T) {
	for status, ms := range map[string]int64{"CREATING": 300000, "CLOSING": 1800000} {
		for _, age := range []int64{ms - 1, ms, ms + 1} {
			v := order.OrderCheck{Funds: order.Funds{Status: status}, AgeMS: age}
			checks, e := compare(v, payment.PaymentCheck{})
			if e != nil {
				t.Fatal(e)
			}
			for _, c := range checks {
				if c.Failed != (c.Rule == "LONG_"+status && age >= ms) {
					t.Fatalf("%s %d %s", status, age, c.Rule)
				}
			}
		}
	}
}
func TestAmounts(t *testing.T) {
	v := order.OrderCheck{Funds: order.Funds{Status: "PAID", Amount: 100, Paid: 100, Winner: "p", Currency: "CNY"}, Refunded: 30, Settled: 30, Held: 70}
	p := payment.PaymentCheck{Attempts: map[string]payment.PaymentAmount{"p": {No: "p", Currency: "CNY", Status: "SUCCEEDED", Amount: 100, Paid: 100}}, Refunded: 30}
	check := func(amount, refund bool) {
		t.Helper()
		c, e := compare(v, p)
		if e != nil || c[2].Failed != amount || c[3].Failed != refund {
			t.Fatalf("amount %t refund %t err %v", amount, refund, e)
		}
	}
	check(false, false)
	v.Held = ^uint64(0)
	check(false, true)
	v.Held = 0
	p.Refunded = 0
	check(false, true)
	p.Refunded = 30
	delete(p.Attempts, "p")
	check(true, false)
}
