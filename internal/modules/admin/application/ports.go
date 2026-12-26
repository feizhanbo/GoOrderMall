package application

import (
	"context"
	"ordersys/internal/modules/admin/domain"
	"time"
)

type Store interface {
	Check(context.Context) error
	Find(context.Context, string) (domain.Admin, error)
	Locate(context.Context, []byte) (domain.Refresh, error)
	Within(context.Context, func(Tx) error) error
}
type Tx interface {
	Guard() error
	Count() (int, error)
	Create(string, string) (domain.Admin, error)
	Roles(uint64, []string) error
	Status(uint64, string, time.Time) error
	SuperCount() (int, error)
	Audit(string, *uint64, domain.Admin, *domain.Admin, string, string, time.Time) error

	Now() (time.Time, error)

	User(uint64) (domain.Admin, error)
	Session(uint64) (domain.Session, error)
	Refresh([]byte) (domain.Refresh, error)
	NewSession(uint64, time.Time, time.Time) (domain.Session, error)
	InsertRefresh(uint64, []byte, time.Time) error
	UseRefresh(uint64, time.Time) error
	Revoke(uint64, time.Time, string) error
	LoginAt(uint64, time.Time) error
	Permission(uint64, string) (bool, error)
}
type TokenCodec interface {
	Sign(uint64, uint64, time.Time, time.Time, string) (string, error)
	Verify(string) (uint64, uint64, error)
}
