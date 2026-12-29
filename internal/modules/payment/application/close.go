package application

import (
	"context"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
)

type Closer struct{ Service }

func (c Closer) Winner(ctx context.Context, x api.Succeeded) (bool, error) {
	return c.Store.Winner(ctx, x)
}

// Seal even an empty gate. A disabled adapter cannot establish a channel result.
func (c Closer) Settle(ctx context.Context, no string) (api.Settlement, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Store.Timeout)
	defer cancel()
	var out api.Settlement
	r, e := c.Store.Seal(ctx, no)
	if e != nil {
		return out, e
	}
	out.Status = r.Status
	if !domain.Terminal(r.Status) {
		if c.Channel == nil {
			return out, domain.Conflict
		}
		// Once sealed, respect the existing channel verification backoff.
		if r.Closing && (r.Status == "UNKNOWN" || r.Status == "PROCESSING") {
			return out, nil
		}
		v, e := c.Verify(ctx, r.No)
		if e != nil {
			return out, e
		}
		out.Status = v.Status
	}
	if domain.Terminal(out.Status) {
		out.Charges, e = c.Store.Charges(ctx, no)
	}
	return out, e
}

func (c Closer) RegisterReversal(ctx context.Context, no, payment, trade string) (string, error) {
	return c.Store.RegisterReversal(ctx, no, payment, trade)
}
