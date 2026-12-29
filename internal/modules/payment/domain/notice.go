package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"ordersys/internal/shared/contract"
)

const Path = "/callbacks/v1/payments/MOCK"
const Merchant = "ordersys-mock"
const App = "ordersys"

type Notice struct {
	Refund        string             `json:"refund_no,omitempty"`
	ChannelRefund string             `json:"channel_refund_no,omitempty"`
	Event         string             `json:"channel_event_id"`
	Payment       string             `json:"payment_no"`
	Order         string             `json:"order_no"`
	Trade         string             `json:"channel_trade_no"`
	Merchant      string             `json:"merchant_no"`
	App           string             `json:"app_id"`
	Env           string             `json:"environment"`
	Amount        uint64             `json:"amount"`
	Currency      string             `json:"currency"`
	Status        string             `json:"status"`
	At            contract.Timestamp `json:"occurred_at"`
}

func Sign(key, stamp string, b []byte) string {
	return SignPath(key, stamp, Path, b)
}
func SignPath(key, stamp, path string, b []byte) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(stamp + "\n" + path + "\n"))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

const Mismatch Fault = "PAYMENT_AMOUNT_MISMATCH"
const Collision Fault = "CALLBACK_CONFLICT"
