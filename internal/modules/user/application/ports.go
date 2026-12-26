package application

import (
	"context"
	"ordersys/internal/modules/user/domain"
	"time"
)

type Store interface {
	Check(context.Context) error
	Find(context.Context, string) (domain.User, error)
	Locate(context.Context, []byte) (domain.Refresh, error)
	Within(context.Context, func(Tx) error) error
}
type Tx interface {
	Addresses(uint64) ([]domain.Address, error)
	Address(uint64, uint64) (domain.Address, error)
	LockAddresses(uid, target uint64) (int, []domain.Address, error)
	InsertAddress(uint64, domain.Address) (uint64, error)
	SaveAddress(uint64, domain.Address) error
	RemoveAddress(uint64, uint64) error
	Now() (time.Time, error)
	Create(string, string, string) (domain.User, error)
	User(uint64) (domain.User, error)
	Session(uint64) (domain.Session, error)
	Refresh([]byte) (domain.Refresh, error)
	NewSession(uint64, time.Time, time.Time) (domain.Session, error)
	InsertRefresh(uint64, []byte, time.Time) error
	UseRefresh(uint64, time.Time) error
	Revoke(uint64, time.Time, string) error
	LoginAt(uint64, time.Time) error
	Profile(uint64, *string, *string) error
	Status(uint64, string, time.Time) error
}
type TokenCodec interface {
	Sign(uint64, uint64, time.Time, time.Time, string) (string, error)
	Verify(string) (uint64, uint64, error)
}
