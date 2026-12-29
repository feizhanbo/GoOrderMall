package api

import "errors"

var ErrInsufficient = errors.New("insufficient points")

type Reservation struct {
	No, Order, Status string
	User              uint64
	Points            int64
}
