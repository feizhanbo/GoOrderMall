package application

import (
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/payment/domain"
	"testing"
)

func TestStatementConflicts(t *testing.T) {
	for _, tc := range []struct {
		state, reason string
		amount        uint64
		no            string
	}{
		{"FAILED", "TERMINAL_CONFLICT", 100, "p"},
		{"CLOSED", "TERMINAL_CONFLICT", 100, "p"},
		{"UNKNOWN", "AMOUNT_MISMATCH", 101, "p"},
		{"UNKNOWN", "IDENTITY_MISMATCH", 100, "other"},
	} {
		local := domain.LocalBill{Bill: domain.Bill{No: "p", Request: "r", Order: "o", Status: tc.state, Amount: 100}, Currency: "CNY"}
		remote := domain.Bill{No: tc.no, Request: "r", Order: "o", Status: "SUCCEEDED", Environment: "test", Amount: tc.amount}
		got := compare(domain.Check{Local: local, Channel: remote}, domain.PaymentBill, "test", order.Funds{Amount: 100, Currency: "CNY"}, true)
		if got.Disposition != "MANUAL" || got.Reason != tc.reason {
			t.Fatal(got)
		}
	}
}
