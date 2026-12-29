package infrastructure

import (
	"context"
	"database/sql"
	"ordersys/internal/modules/point/api"
	"time"
)

const reservation = "SELECT freeze_no,user_id,biz_no,points,status FROM point_freeze WHERE biz_type='ORDER' AND "

func scanReservation(row *sql.Row) (r api.Reservation, e error) {
	e = row.Scan(&r.No, &r.User, &r.Order, &r.Points, &r.Status)
	if e == sql.ErrNoRows {
		e = api.ErrMissing
	}
	return
}
func (s Store) ByOrder(ctx context.Context, order string) (api.Reservation, error) {
	r, e := scanReservation(s.DB.QueryRowContext(ctx, reservation+"biz_no=?", order))
	if r.Status == "DENIED" {
		return api.Reservation{}, api.ErrMissing
	}
	return r, e
}
func (s Store) Freeze(ctx context.Context, user uint64, order string, n int64, d time.Duration) (api.Reservation, error) {
	var out api.Reservation
	err := s.write(ctx, user, func(tx *sql.Tx, a api.Account) error {
		v, e := scanReservation(tx.QueryRowContext(ctx, reservation+"biz_no=? FOR UPDATE", order))
		if e == nil {
			if v.User != user || v.Points != n {
				return api.ErrConflict
			}
			out = v
			return nil
		}
		if e != api.ErrMissing {
			return e
		}
		no, e := uuid()
		if e != nil {
			return e
		}
		key := "FREEZE:" + order
		if n > a.Available {
			out.Status = "DENIED"
			return one(tx.ExecContext(ctx, "INSERT INTO point_freeze(freeze_no,user_id,biz_type,biz_no,points,idempotency_key,status) VALUES (?,?,'ORDER',?,?,?,'DENIED')", no, user, order, n, key))
		}
		if e = one(tx.ExecContext(ctx, "INSERT INTO point_freeze(freeze_no,user_id,biz_type,biz_no,points,idempotency_key) VALUES (?,?,'ORDER',?,?,?)", no, user, order, n, key)); e != nil {
			return e
		}
		_, e = post(ctx, tx, a, api.Request{User: user, Points: n, Kind: "ORDER", Source: order, Key: key, Description: "订单冻结"}, "FREEZE", "", no, d)
		out = api.Reservation{User: user, Order: order, No: no, Status: "FROZEN", Points: n}
		return e
	})
	if err != nil {
		return api.Reservation{}, err
	}
	if out.Status == "DENIED" {
		return api.Reservation{}, api.ErrInsufficient
	}
	return out, nil
}
func (s Store) Finish(ctx context.Context, no, target string, d time.Duration) (api.Reservation, error) {
	op, column, name, desc := "CONSUME", "consumed_at", "PointFreezeConsumed", "订单消费"
	if target == "RELEASED" {
		op, column, name, desc = "RELEASE", "released_at", "PointFreezeReleased", "订单释放"
	} else if target != "CONSUMED" {
		return api.Reservation{}, api.ErrInvalid
	}
	// Resolve immutable owner first. All writers lock account before reservation.
	initial, e := scanReservation(s.DB.QueryRowContext(ctx, reservation+"freeze_no=?", no))
	if e != nil {
		return api.Reservation{}, e
	}
	var out api.Reservation
	e = s.write(ctx, initial.User, func(tx *sql.Tx, a api.Account) error {
		v, e := scanReservation(tx.QueryRowContext(ctx, reservation+"freeze_no=? FOR UPDATE", no))
		if e != nil {
			return e
		}
		if v.User != initial.User {
			return api.ErrConflict
		}
		if v.Status == target {
			out = v
			return nil
		}
		if v.Status != "FROZEN" {
			return api.ErrConflict
		}
		if e = one(tx.ExecContext(ctx, "UPDATE point_freeze SET status=?,"+column+"=UTC_TIMESTAMP(3) WHERE freeze_no=? AND status='FROZEN'", target, no)); e != nil {
			return e
		}
		_, e = post(ctx, tx, a, api.Request{User: v.User, Points: v.Points, Kind: "ORDER", Source: v.Order, Key: op + ":" + no, Description: desc}, op, name, no, d)
		v.Status = target
		out = v
		return e
	})
	if e != nil {
		return api.Reservation{}, e
	}
	return out, nil
}
