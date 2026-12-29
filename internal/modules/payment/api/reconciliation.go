package api

import (
	"context"
	"time"
)

type ReconcileResult struct {
	LocalAmount, ChannelAmount                                          *uint64
	Detected                                                            *time.Time
	Request, No, Order, LocalStatus, ChannelStatus, Reason, Disposition string
	Checked                                                             time.Time
}

type ReconciliationReader interface {
	Reconciliation(context.Context, string, string) ([]ReconcileResult, error)
}
