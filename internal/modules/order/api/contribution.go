package api

import "context"

type Contribution struct {
	ID, User, Amount    uint64
	Kind, Source, Order string
}
type Contributions interface {
	ClaimContribution(context.Context) (Contribution, bool, error)
	AckContribution(context.Context, uint64) error
}
