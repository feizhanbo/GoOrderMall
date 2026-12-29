package application

import (
	"context"
	"database/sql"
	"errors"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"sort"
	"time"
)

type Statement interface {
	Bills(context.Context, string, string, int) ([]domain.Bill, error)
}
type Reconciler struct {
	Store    db.Store
	Provider Statement
	Orders   order.FundsReader
	Log      interface {
		Log(string, string, map[string]any)
	}
}

const pageSize = 32

// Merge two independently paged streams, advancing only through their common
// prefix. A channel outage must never masquerade as a missing statement.
func (r Reconciler) Once(ctx context.Context, kind string) (bool, error) {
	if kind != domain.PaymentBill && kind != domain.RefundBill {
		return false, domain.Invalid
	}
	ctx, cancel := context.WithTimeout(ctx, r.Store.Timeout)
	defer cancel()
	batch, e := r.Store.BeginChecks(ctx, kind)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	local, e := r.Store.LocalBills(ctx, batch, pageSize)
	if e != nil {
		return false, e
	}
	call, stop := context.WithTimeout(ctx, r.Store.Timeout/2)
	bills, err := r.Provider.Bills(call, kind, batch.After, pageSize)
	stop()
	if err != nil {
		if r.Log != nil {
			r.Log.Log("error", "statement unavailable; original request checks continue", map[string]any{"kind": kind})
		}
		return false, errors.Join(err, r.Store.FinishChecks(ctx, batch, nil, batch.After, 5*time.Minute))
	}
	byKey := map[string]domain.Check{}
	for _, v := range local {
		byKey[v.Request] = domain.Check{Local: v}
	}
	for _, x := range bills {
		c := byKey[x.Request]
		c.Channel = x
		byKey[x.Request] = c
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	last, delay := "", 5*time.Minute
	if len(keys) >= pageSize {
		keys = keys[:pageSize]
		last = keys[pageSize-1]
		delay = 0
	}
	var nos, refunds []string
	for _, k := range keys {
		if no := byKey[k].Local.Order; no != "" {
			nos = append(nos, no)
			if kind == domain.RefundBill {
				refunds = append(refunds, byKey[k].Local.No)
			}
		}
	}
	funds, e := r.Orders.Funds(ctx, nos)
	if e != nil {
		return false, e
	}
	refundFacts, e := r.Orders.RefundFunds(ctx, refunds)
	if e != nil {
		return false, e
	}
	var checks []domain.Check
	for _, key := range keys {
		c := byKey[key]
		o, ok := funds[c.Local.Order]
		c = compare(c, kind, r.Store.Env, o, ok)
		if kind == domain.RefundBill && c.Disposition != "MANUAL" {
			v := c.Local
			ref, exists := refundFacts[v.No]
			switch {
			case !exists && v.Kind == "USER":
				c = c.With("REFUND_MISSING", "MANUAL")
			case exists && (ref.Order != v.Order || ref.Payment != v.Payment):
				c = c.With("IDENTITY_MISMATCH", "MANUAL")
			case exists && ref.Amount != v.Amount:
				c = c.With("AMOUNT_MISMATCH", "MANUAL")
			case exists && v.Active == v.Request && domain.Terminal(ref.Status) && ref.Status != c.Channel.Status:
				c = c.With("TERMINAL_CONFLICT", "MANUAL")
			}
		}
		if kind == domain.PaymentBill && c.Disposition == "MATCHED" && c.Local.Status == "SUCCEEDED" {
			matched, e := r.Store.TradesMatch(ctx, c)
			if e != nil {
				return false, e
			}
			if !matched {
				c = c.With("TRADE_MISMATCH", "MANUAL")
			}
		}
		if c.Disposition == "IMPORT" {
			e = r.Store.ImportSuccess(ctx, kind, c)
			switch {
			case errors.Is(e, domain.Conflict):
				c = c.With("RECHECK", "WAIT")
			case errors.Is(e, domain.Mismatch), errors.Is(e, domain.Invalid):
				c = c.With("FACT_CONFLICT", "MANUAL")
			case e != nil:
				return false, e
			default:
				c = c.With("SUCCESS_RECOVERED", "RECOVERED")
			}
		}
		checks = append(checks, c)
	}
	if e = r.Store.FinishChecks(ctx, batch, checks, last, delay); e != nil {
		return false, e
	}
	for _, c := range checks {
		if c.Disposition == "MANUAL" && r.Log != nil {
			no := c.Local.No
			if no == "" {
				no = c.Channel.No
			}
			r.Log.Log("error", "statement discrepancy requires manual investigation", map[string]any{"kind": kind, "biz_no": no, "reason": c.Reason})
		}
	}
	return last != "", nil
}

func compare(c domain.Check, kind, env string, o order.Funds, found bool) domain.Check {
	v, x := c.Local, c.Channel
	manual := func(code string) domain.Check { return c.With(code, "MANUAL") }
	switch {
	case v.Status == "" || v.Status == "MISSING":
		return manual("LOCAL_MISSING")
	case x.Status == "":
		if v.Status == "INIT" {
			return c.With("DISPATCH_PENDING", "WAIT")
		}
		return manual("CHANNEL_MISSING")
	case !found:
		return manual("ORDER_MISSING")
	case x.Environment != env || v.No != x.No || v.Request != x.Request || kind == domain.PaymentBill && v.Order != x.Order:
		return manual("IDENTITY_MISMATCH")
	case v.Currency != "CNY" || o.Currency != v.Currency || v.Amount == 0 || v.Amount != x.Amount || kind == domain.PaymentBill && o.Amount != v.Amount || kind == domain.RefundBill && v.Amount > o.Amount:
		return manual("AMOUNT_MISMATCH")
	case kind == domain.PaymentBill && v.Status == "SUCCEEDED" && (v.Paid != v.Amount || o.Winner == v.No && o.Paid != v.Amount):
		return manual("PAID_MISMATCH")
	case x.Status == "SUCCEEDED" && v.Status == "SUCCEEDED":
		return c.With("MATCH", "MATCHED")
	case x.Status == "SUCCEEDED":
		if (v.Status != "INIT" && v.Status != "PROCESSING" && v.Status != "UNKNOWN") || kind == domain.RefundBill && v.Active != v.Request {
			return manual("TERMINAL_CONFLICT")
		}
		if x.At.IsZero() || kind == domain.PaymentBill && len(x.Trades) == 0 {
			return manual("INVALID_SUCCESS")
		}
		return c.With("SUCCESS_MISSING", "IMPORT")
	case domain.Terminal(v.Status) && v.Status != x.Status:
		return manual("TERMINAL_CONFLICT")
	case v.Status == "UNKNOWN" || x.Status == "UNKNOWN" || v.Manual && !domain.Terminal(v.Status):
		if v.Manual {
			return manual("FOLLOW_UP")
		}
		return c.With("UNKNOWN", "WAIT")
	case v.Status != x.Status:
		return c.With("CHECK_PENDING", "WAIT")
	default:
		return c.With("MATCH", "MATCHED")
	}
}
