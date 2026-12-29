package domain

import "time"

const PaymentBill = "PAYMENT"
const RefundBill = "REFUND"

type Bill struct {
	Request, No, Order, Status, Environment string
	Amount                                  uint64
	At                                      time.Time
	Trades                                  []string
}

type LocalBill struct {
	Bill
	Currency, Active, Payment, Kind string
	Manual                          bool
	Paid                            uint64
}

type Check struct {
	Local               LocalBill
	Channel             Bill
	Reason, Disposition string
}

func (c Check) With(reason, disposition string) Check {
	c.Reason = reason
	c.Disposition = disposition
	return c
}
