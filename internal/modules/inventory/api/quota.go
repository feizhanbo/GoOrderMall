package api

import "context"

const (
	Seckill      = "SECKILL"
	Rejected     = "REJECTED"
	QuotaOpen    = "OPEN"
	QuotaStopped = "STOPPED"
	QuotaDrained = "DRAINED"
)

type QuotaKey struct {
	SessionID, SKU uint64
	Warehouse      string
}
type Quota struct {
	QuotaKey
	Total, Available, Reserved, Sold, Released uint64
	Status                                     string
	Version, CloseVersion                      uint64
}
type QuotaRequest struct {
	QuotaKey
	RequestNo, OrderNo string
	UserID, Quantity   uint64
}
type QuotaReservation struct {
	QuotaRequest
	No, Status string
}
type QuotaDecision struct{ RequestNo, OrderNo, ReservationNo string }
type QuotaReceipt struct {
	LedgerNo, ReturnTo string
	Version            uint64
}

// QuotaService is internal. After StopReturn only previously accepted requests may reserve.
// DrainQuota requires the caller to reconcile all outstanding creation requests first.
// A committed Rejected reservation always replays with ErrInsufficient.
type QuotaService interface {
	CancelAllocation(context.Context, QuotaKey, uint64) error
	AllocateQuota(context.Context, QuotaKey, uint64) (QuotaReceipt, error)
	QueryQuota(context.Context, QuotaKey) (Quota, error)
	StopReturn(context.Context, QuotaKey, uint64) (QuotaReceipt, error)
	DrainQuota(context.Context, QuotaKey, uint64) (QuotaReceipt, error)
	ReserveQuota(context.Context, QuotaRequest) (QuotaReservation, error)
	QueryReservation(context.Context, string) (QuotaReservation, error)
	ConfirmQuota(context.Context, QuotaDecision) (QuotaReceipt, error)
	ReleaseQuota(context.Context, QuotaDecision) (QuotaReceipt, error)
}
