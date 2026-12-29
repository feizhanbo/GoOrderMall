package application

import (
	"context"
	"database/sql"
	"errors"
	inv "ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/order/api"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	"ordersys/internal/shared/contract"
	"time"
)

func (s Recovery) QueryByRequest(ctx context.Context, request string) (o api.SeckillOrder, e error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var deadline sql.NullTime
	var digest []byte
	e = s.DB.QueryRowContext(ctx, `SELECT l.request_no,l.order_no,m.status,COALESCE(l.reservation_no,''),m.payment_deadline,m.payable_amount,l.command_digest
 FROM order_seckill_link l JOIN order_main m ON m.order_no=l.order_no AND m.order_type='SECKILL' WHERE l.request_no=?`, request).Scan(&o.Request, &o.No, &o.Status, &o.Reservation, &deadline, &o.Amount, &digest)
	if errors.Is(e, sql.ErrNoRows) {
		return o, api.ErrRequestMissing
	}
	if e != nil {
		return o, e
	}
	copy(o.Digest[:], digest)
	if deadline.Valid {
		o.Deadline = &contract.Timestamp{Time: deadline.Time}
	}
	return
}

func (s Recovery) quotaRequest(ctx context.Context, m db.Record, items []domain.Snapshot) (inv.QuotaRequest, inv.QuotaService, error) {
	var x inv.QuotaRequest
	svc, ok := s.Inventory.(inv.QuotaService)
	if !ok || len(items) != 1 {
		return x, nil, domain.ErrUncertain
	}
	x.OrderNo = m.No
	x.UserID = m.UID
	x.SKU = items[0].SKU
	x.Quantity = items[0].Quantity
	x.Warehouse = inv.DefaultWarehouse
	e := s.DB.QueryRowContext(ctx, "SELECT request_no,session_id FROM order_seckill_link WHERE order_no=?", m.No).Scan(&x.RequestNo, &x.SessionID)
	return x, svc, e
}

func (s Recovery) resumeSeckill(ctx context.Context, m db.Record, items []domain.Snapshot, trace string) (domain.Summary, error) {
	x, svc, e := s.quotaRequest(ctx, m, items)
	if e != nil {
		return m.Summary, e
	}
	return s.reserveAndComplete(ctx, m, items, trace, x, svc)
}
func (s Recovery) reserveAndComplete(ctx context.Context, m db.Record, items []domain.Snapshot, trace string, x inv.QuotaRequest, svc inv.QuotaService) (domain.Summary, error) {
	v, e := svc.QueryReservation(ctx, x.RequestNo)
	if errors.Is(e, inv.ErrMissing) {
		v, e = svc.ReserveQuota(ctx, x)
		if e != nil {
			// A response loss or an insufficient decision must both be verified by request number.
			v, e = svc.QueryReservation(ctx, x.RequestNo)
		}
	}
	if e != nil {
		return m.Summary, e
	}
	if v.QuotaRequest != x || v.No == "" {
		return m.Summary, domain.ErrUncertain
	}
	failure := ""
	switch v.Status {
	case inv.Reserved:
	case inv.Rejected:
		failure = "INVENTORY_INSUFFICIENT"
	default:
		return m.Summary, domain.ErrUncertain
	}
	return s.complete(ctx, m, items, v.No, failure, trace, 10*time.Minute)
}

func (s Recovery) quotaStatus(ctx context.Context, m db.Record, res string, items []domain.Snapshot, release bool) (string, error) {
	x, svc, e := s.quotaRequest(ctx, m, items)
	if e != nil {
		return "", e
	}
	v, e := svc.QueryReservation(ctx, x.RequestNo)
	if e != nil {
		return "", e
	}
	if v.No == "" || v.No != res || v.QuotaRequest != x {
		return "", domain.ErrUncertain
	}
	if release {
		_, e = svc.ReleaseQuota(ctx, inv.QuotaDecision{RequestNo: x.RequestNo, OrderNo: m.No, ReservationNo: res})
	}
	return v.Status, e
}

// ResumeSeckillOrder accepts an existing, immutable anchor. A conflicting
// command must never reach Inventory, even after an ambiguous prior commit.
func (s Recovery) ResumeSeckillOrder(ctx context.Context, c api.CreateOrderCommand, trace string) (api.SeckillOrder, error) {
	digest, e := c.Digest()
	if e != nil {
		return api.SeckillOrder{}, e
	}
	o, e := s.QueryByRequest(ctx, c.Request)
	if e != nil {
		return o, e
	}
	if digest != o.Digest {
		return api.SeckillOrder{}, api.ErrRequestConflict
	}
	if o.Status != "CREATING" {
		return o, nil
	}
	if _, e = s.Resume(ctx, o.No, trace); e != nil {
		return o, e
	}
	return s.QueryByRequest(ctx, c.Request)
}

func (s Recovery) CreateSeckillOrder(ctx context.Context, c api.CreateOrderCommand, trace string) (api.SeckillOrder, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	o, e := s.ResumeSeckillOrder(ctx, c, trace)
	if !errors.Is(e, api.ErrRequestMissing) {
		return o, e
	}
	m, anchorErr := s.InsertSeckill(ctx, c, trace)
	if anchorErr == nil {
		svc, ok := s.Inventory.(inv.QuotaService)
		if !ok {
			return o, domain.ErrUncertain
		}
		x := inv.QuotaRequest{QuotaKey: inv.QuotaKey{SessionID: c.Session, SKU: c.SKU, Warehouse: inv.DefaultWarehouse}, RequestNo: c.Request, OrderNo: m.No, UserID: c.User, Quantity: c.Quantity}
		var item domain.Snapshot
		item.SKU, item.Quantity = c.SKU, c.Quantity
		if _, e = s.reserveAndComplete(ctx, m, []domain.Snapshot{item}, trace, x, svc); e != nil {
			return o, e
		}
		return s.QueryByRequest(ctx, c.Request)
	}
	// A competing creator or a lost COMMIT response can leave a valid anchor.
	o, e = s.ResumeSeckillOrder(ctx, c, trace)
	if anchorErr != nil && errors.Is(e, api.ErrRequestMissing) {
		return o, anchorErr
	}
	return o, e
}

// RequestForOrder returns an empty request only for an ordinary order.
func (s Recovery) RequestForOrder(ctx context.Context, no string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var kind, req string
	e := s.DB.QueryRowContext(ctx, `SELECT m.order_type,COALESCE(l.request_no,'') FROM order_main m LEFT JOIN order_seckill_link l ON l.order_no=m.order_no WHERE BINARY m.order_no=?`, no).Scan(&kind, &req)
	if e == nil && kind == "SECKILL" && req == "" {
		return "", domain.ErrUncertain
	}
	return req, e
}
