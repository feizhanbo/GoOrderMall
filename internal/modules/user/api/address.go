package api

import (
	"context"
	"ordersys/internal/shared/contract"
)

type AddressSnapshot struct {
	ID            contract.ID `json:"address_id"`
	RecipientName string      `json:"recipient_name"`
	Phone         string      `json:"phone"`
	Province      string      `json:"province"`
	City          string      `json:"city"`
	District      string      `json:"district"`
	Detail        string      `json:"detail"`
	PostalCode    *string     `json:"postal_code"`
}
type Address struct {
	AddressSnapshot
	Default bool `json:"is_default"`
}
type AddressList struct {
	Items []Address `json:"items"`
}

// PostalSet distinguishes an explicit null from an omitted postal code.
type AddressInput struct {
	RecipientName, Phone, Province, City, District, Detail, PostalCode *string
	PostalSet                                                          bool
	Default                                                            *bool
}
type Addresses interface {
	ListAddresses(context.Context, Identity) (AddressList, error)
	GetAddress(context.Context, Identity, uint64) (Address, error)
	CreateAddress(context.Context, Identity, AddressInput) (Address, error)
	UpdateAddress(context.Context, Identity, uint64, AddressInput) (Address, error)
	DeleteAddress(context.Context, Identity, uint64) error
	GetAddressSnapshot(context.Context, uint64, uint64) (AddressSnapshot, error)
}
