package application

import (
	"context"
	"errors"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/payment/api"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
)

type Service struct {
	Store   db.Store
	Orders  order.PaymentReader
	Channel domain.Channel
	Log     interface {
		Log(string, string, map[string]any)
	}
}

var _ api.Service = Service{}

func (s Service) order(ctx context.Context, uid uint64, no string) (order.Payable, error) {
	o, e := s.Orders.PaymentOrder(ctx, uid, no)
	if errors.Is(e, order.ErrMissing) {
		return o, domain.Missing
	}
	if e == nil && (uid == 0 || o.UserID != uid || o.No != no || o.ID == 0) {
		return o, domain.Missing
	}
	return o, e
}
func (s Service) Create(ctx context.Context, uid uint64, no, key string) (api.Payment, int, error) {
	ctx, c := context.WithTimeout(ctx, s.Store.Timeout)
	defer c()
	if strings.TrimSpace(key) == "" || len(key) > 128 {
		return api.Payment{}, 0, domain.Invalid
	}
	o, e := s.order(ctx, uid, no)
	if e != nil {
		return api.Payment{}, 0, e
	}
	r, fresh, e := s.Store.Register(ctx, o, key)
	if e != nil {
		return api.Payment{}, 0, e
	}
	status := 200
	if fresh {
		status = 201
		call, stop := channelBudget(ctx)
		defer stop()
		var fact domain.Fact
		if domain.Now().Before(r.Expires.Time) {
			fact, e = s.Channel.Create(call, r)
		} else {
			fact, e = s.Channel.Close(call, r)
		}
		if e != nil {
			fact = domain.Fact{Status: "UNKNOWN"}
		}
		result, err := s.apply(ctx, r, fact)
		if err != nil {
			return r.View(), 202, nil
		}
		r = result
	}
	if r.Status == "UNKNOWN" || r.Status == "INIT" {
		status = 202
	}
	return r.View(), status, nil
}
func (s Service) apply(ctx context.Context, r domain.Record, f domain.Fact) (domain.Record, error) {
	v, alarm, e := s.Store.Apply(ctx, r, f)
	if s.Log != nil {
		if e != nil {
			s.Log.Log("warn", "payment awaits verification", map[string]any{"payment_no": r.No})
		} else if alarm {
			s.Log.Log("error", "payment unknown for 30 minutes, manual follow-up required", map[string]any{"payment_no": r.No, "order_no": r.Order})
		}
	}
	return v, e
}
func (s Service) Get(ctx context.Context, uid uint64, no string) (api.Payment, error) {
	ctx, c := context.WithTimeout(ctx, s.Store.Timeout)
	defer c()
	r, e := s.Store.Read(ctx, uid, no)
	if e != nil {
		return api.Payment{}, e
	}
	return r.View(), nil
}
func (s Service) List(ctx context.Context, uid uint64, no string, page, size uint64) (contract.Page[api.Payment], error) {
	ctx, c := context.WithTimeout(ctx, s.Store.Timeout)
	defer c()
	if page == 0 || page > 2147483647 || size == 0 || size > 100 {
		return contract.Page[api.Payment]{}, domain.Invalid
	}
	if _, e := s.order(ctx, uid, no); e != nil {
		return contract.Page[api.Payment]{}, e
	}
	return s.Store.Page(ctx, uid, no, page, size)
}
func (s Service) CloseAndQuery(ctx context.Context, no string) (api.Payment, error) {
	ctx, c := context.WithTimeout(ctx, s.Store.Timeout)
	defer c()
	if no == "" || len(no) > 64 {
		return api.Payment{}, domain.Invalid
	}
	r, e := s.Store.Seal(ctx, no)
	if e != nil || domain.Terminal(r.Status) {
		return r.View(), e
	}
	p, err := s.Verify(ctx, r.No)
	if err != nil {
		return r.View(), err
	}
	return p, nil
}

var ErrChecking = errors.New("payment verification already claimed")

func (s Service) Verify(ctx context.Context, no string) (api.Payment, error) {
	return s.verify(ctx, no, false)
}
func (s Service) verify(ctx context.Context, no string, due bool) (api.Payment, error) {
	ctx, c := context.WithTimeout(ctx, s.Store.Timeout)
	defer c()
	r, ok, e := s.Store.Claim(ctx, no, due)
	if e != nil {
		return api.Payment{}, e
	}
	if !ok {
		return api.Payment{}, ErrChecking
	}
	call, stop := channelBudget(ctx)
	defer stop()
	var f domain.Fact
	if r.Closing {
		f, e = s.Channel.Close(call, r)
	} else {
		f, e = s.Channel.Query(call, r)
		if errors.Is(e, domain.Missing) {
			// The original number is still authoritative after a crash before dispatch.
			if domain.Now().Before(r.Expires.Time) {
				f, e = s.Channel.Create(call, r)
			} else {
				f, e = s.Channel.Close(call, r)
			}
		}
	}
	if e != nil {
		f = domain.Fact{Status: "UNKNOWN"}
	}
	v, e := s.apply(ctx, r, f)
	if e != nil {
		return r.View(), e
	}
	return v.View(), nil
}
func (s Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		check, c := context.WithTimeout(ctx, s.Store.Timeout)
		no, e := s.Store.Due(check)
		c()
		if e == nil && no != "" {
			_, e = s.verify(ctx, no, true)
			if e == nil {
				continue
			}
		}
		if e != nil && s.Log != nil && !errors.Is(e, ErrChecking) && ctx.Err() == nil {
			s.Log.Log("warn", "payment check deferred", map[string]any{"payment_no": no})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Keep a transaction budget for UNKNOWN after a channel timeout.
func channelBudget(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, _ := ctx.Deadline()
	return context.WithTimeout(ctx, time.Until(deadline)*2/3)
}
