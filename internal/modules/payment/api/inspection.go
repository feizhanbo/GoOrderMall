package api

import "context"

type PaymentAmount struct {
	No, Status, Currency string
	Amount, Paid         uint64
}
type PaymentCheck struct {
	Attempts map[string]PaymentAmount
	Refunded uint64
}
type InspectionReader interface {
	PaymentFacts(context.Context, []string) (map[string]PaymentCheck, error)
}
