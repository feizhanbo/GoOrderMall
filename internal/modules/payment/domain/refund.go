package domain

import "time"

const RefundPath = "/callbacks/v1/refunds/MOCK"

type RefundOutcome struct {
	No, Request, Status string
	At                  time.Time
	Amount              uint64
	Retryable, Resolved bool
}

func RefundRetry(count int) time.Duration {
	delays := [...]int{1, 5, 15, 30, 60}
	if count < 0 || count >= len(delays) {
		return 0
	}
	return time.Duration(delays[count]) * time.Minute
}
