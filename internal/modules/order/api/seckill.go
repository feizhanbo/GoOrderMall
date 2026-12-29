package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
)

var ErrRequestMissing = errors.New("seckill order not found")
var ErrRequestConflict = errors.New("seckill order command mismatch")

type FrozenSKU struct {
	Product     uint64            `json:"product_id,string"`
	SKU         uint64            `json:"sku_id,string"`
	ProductName string            `json:"product_name"`
	Name        string            `json:"sku_name"`
	Attributes  map[string]string `json:"attributes"`
}
type CreateOrderCommand struct {
	Request  string               `json:"request_no"`
	Session  uint64               `json:"session_id,string"`
	Version  uint64               `json:"session_version,string"`
	User     uint64               `json:"user_id,string"`
	SKU      uint64               `json:"sku_id,string"`
	Quantity uint64               `json:"quantity"`
	Item     FrozenSKU            `json:"sku_snapshot"`
	Address  user.AddressSnapshot `json:"address_snapshot"`
	Price    uint64               `json:"unit_price"`
	Currency string               `json:"currency"`
	Accepted contract.Timestamp   `json:"accepted_at"`
}
type SeckillOrder struct {
	Request, No, Status, Reservation string
	Deadline                         *contract.Timestamp
	Amount                           uint64
	Digest                           [32]byte
}
type Seckill interface {
	CreateSeckillOrder(context.Context, CreateOrderCommand, string) (SeckillOrder, error)
	QueryByRequest(context.Context, string) (SeckillOrder, error)
}

func (c CreateOrderCommand) Digest() ([32]byte, error) {
	b, e := json.Marshal(c)
	return sha256.Sum256(b), e
}
