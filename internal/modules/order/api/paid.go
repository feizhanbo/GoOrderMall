package api

import "ordersys/internal/shared/contract"

type Paid struct {
	Order       string             `json:"order_no"`
	Payment     string             `json:"payment_no"`
	User        string             `json:"user_id"`
	Amount      uint64             `json:"paid_amount"`
	Currency    string             `json:"currency"`
	At          contract.Timestamp `json:"paid_at"`
	Reservation string             `json:"reservation_no"`
}
