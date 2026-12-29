package application

import (
	"context"
	"ordersys/internal/modules/order/domain"
	db "ordersys/internal/modules/order/infrastructure"
	point "ordersys/internal/modules/point/api"
	"ordersys/internal/platform/tasks"
)

const consumePoints = "order.points.consume"
const returnPoints = "order.points.return"

func (s Recovery) assetTask(refund bool) tasks.Registration {
	kind := consumePoints
	if refund {
		kind = returnPoints
	}
	return tasks.Registration{Type: kind, Concurrency: 2, Timeout: s.Timeout, Handler: func(ctx context.Context, t tasks.Task) error {
		return tasks.Retryable(s.PostPoints(ctx, t.BizKey, refund))
	}}
}

// PostPoints rechecks the winning order before every attempt, including refunds arriving first.
func (s Recovery) PostPoints(ctx context.Context, no string, refund bool) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if s.Points == nil {
		return domain.ErrUncertain
	}
	order := no
	var amount int64
	var uid uint64
	if refund {
		var posted bool
		if e := s.DB.QueryRowContext(ctx, "SELECT order_no,user_id,points_returned,points_posted FROM order_refund WHERE refund_no=? AND status='SUCCEEDED' AND refund_kind='USER' AND points_returned>0", no).Scan(&order, &uid, &amount, &posted); e != nil {
			return e
		}
		if posted {
			return nil
		}
	}
	var user uint64
	var freeze string
	var used int64
	var consumed bool
	if e := s.DB.QueryRowContext(ctx, "SELECT user_id,point_freeze_no,points_used,points_consumed FROM order_main WHERE order_no=? AND winning_payment_no IS NOT NULL AND paid_amount=payable_amount AND points_used>0", order).Scan(&user, &freeze, &used, &consumed); e != nil {
		return e
	}
	if refund && (uid != user || amount > used) {
		return domain.ErrUncertain
	}
	if !consumed {
		r, e := s.Points.ByOrder(ctx, order)
		if e != nil {
			return e
		}
		if r.No != freeze || r.Points != used || r.User != user {
			return domain.ErrUncertain
		}
		if _, e = s.Points.Consume(ctx, freeze); e != nil {
			return e
		}
		if e = db.One(s.DB.ExecContext(ctx, "UPDATE order_main SET points_consumed=1,version=version+1 WHERE order_no=? AND points_consumed=0", order)); e != nil {
			return e
		}
	}
	if !refund {
		return nil
	}
	req := point.Request{User: user, Kind: "ORDER_REFUND", Source: no, Key: "REFUND:" + no, Points: amount, Description: "订单退款返还积分"}
	if _, e := s.Points.Grant(ctx, req); e != nil {
		return e
	}
	return db.One(s.DB.ExecContext(ctx, "UPDATE order_refund SET points_posted=1 WHERE refund_no=? AND points_posted=0", no))
}
