package api

import (
	"ordersys/internal/shared/contract"
	"time"
)

type Denial string

func (d Denial) Error() string { return string(d) }

type Submit struct {
	SKU      uint64 `json:"sku_id,string"`
	Address  uint64 `json:"address_id,string"`
	Version  uint64 `json:"session_version,string"`
	Quantity uint32 `json:"quantity"`
}
type Request struct {
	Submit
	User, Session, Epoch, Price                   uint64
	Key, No, Trace, Event, Status, Failure, Order string
	Digest, Snapshot                              []byte
	Created, Updated                              time.Time
}
type Accepted struct {
	No      string `json:"request_no"`
	Status  string `json:"status"`
	Message string `json:"message"`
}
type Result struct {
	No      string             `json:"request_no"`
	Status  string             `json:"status"`
	Order   *string            `json:"order_no"`
	Code    *string            `json:"failure_code"`
	Message *string            `json:"failure_message"`
	Updated contract.Timestamp `json:"updated_at"`
}
