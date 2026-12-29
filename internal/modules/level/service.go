package level

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"ordersys/internal/modules/level/api"
	"ordersys/internal/modules/level/domain"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"strconv"
	"time"
)

type Service struct {
	DB      *sql.DB
	Timeout time.Duration
}

func id(u uint64) string { return strconv.FormatUint(u, 10) }
func one(r sql.Result, e error) error {
	if e != nil {
		return fmt.Errorf("level write: %w", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return api.Conflict
	}
	return nil
}
func (s Service) within(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	ctx, c := context.WithTimeout(ctx, s.Timeout)
	defer c()
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = fn(ctx, tx); e != nil {
		return e
	}
	return tx.Commit()
}

type version struct {
	api.Rules
	ID uint64
}

func current(ctx context.Context, t *sql.Tx) (v version, e error) {
	if e = t.QueryRowContext(ctx, "SELECT id,version_code FROM level_rule_version WHERE active_key=1 FOR SHARE").Scan(&v.ID, &v.Version); e != nil {
		return
	}
	rows, e := t.QueryContext(ctx, "SELECT level_code,level_name,min_contribution_amount DIV 100,weight FROM level_rule WHERE rule_version_id=? ORDER BY sort_order", v.ID)
	if e != nil {
		return v, e
	}
	defer rows.Close()
	for rows.Next() {
		var r api.Rule
		if e = rows.Scan(&r.Code, &r.Name, &r.Minimum, &r.Weight); e != nil {
			return v, e
		}
		v.Rules.Rules = append(v.Rules.Rules, r)
	}
	if e = rows.Err(); e != nil {
		return v, e
	}
	if !domain.Valid(v.Rules.Rules) {
		return v, api.Invalid
	}
	return v, nil
}
func (s Service) Rules(ctx context.Context) (v api.Rules, e error) {
	e = s.within(ctx, func(ctx context.Context, t *sql.Tx) error { x, err := current(ctx, t); v = x.Rules; return err })
	return
}
func (s Service) Current(ctx context.Context, u uint64) (x api.Snapshot, e error) {
	if u == 0 {
		return x, api.Invalid
	}
	e = s.within(ctx, func(ctx context.Context, t *sql.Tx) error {
		v, err := current(ctx, t)
		if err != nil {
			return err
		}
		var n uint64
		err = t.QueryRowContext(ctx, "SELECT contribution_amount FROM level_user WHERE user_id=?", u).Scan(&n)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		x = domain.Match(v.Rules, n)
		return nil
	})
	return
}
func (s Service) event(ctx context.Context, t *sql.Tx, kind, aggregate, target, route, trace string, data any) error {
	b, e := json.Marshal(data)
	if e != nil {
		return e
	}
	var n [16]byte
	if _, e = rand.Read(n[:]); e != nil {
		return e
	}
	n[6] = n[6]&15 | 64
	n[8] = n[8]&63 | 128
	no := fmt.Sprintf("%x-%x-%x-%x-%x", n[:4], n[4:6], n[6:8], n[8:10], n[10:])
	env := event.Envelope{EventID: no, EventType: kind, EventVersion: 1, Producer: "level", AggregateType: aggregate, AggregateID: contract.ID(target), TraceID: trace, OccurredAt: contract.Timestamp{Time: time.Now().UTC().Truncate(time.Millisecond)}, Payload: b}
	w, e := outbox.Bind(t, s.Timeout)
	if e != nil {
		return e
	}
	return w.Append(ctx, outbox.Record{RoutingKey: route, Envelope: env})
}
func (s Service) save(ctx context.Context, t *sql.Tx, v version, u, n uint64, old string) error {
	x := domain.Match(v.Rules, n)
	if e := one(t.ExecContext(ctx, "UPDATE level_user SET rule_version_id=?,level_code=?,level_name=?,contribution_amount=? WHERE user_id=?", v.ID, x.Code, x.Name, n, u)); e != nil {
		return e
	}
	if old == x.Code {
		return nil
	}
	if e := one(t.ExecContext(ctx, "INSERT INTO level_change_log(user_id,from_level_code,to_level_code,rule_version_id,contribution_amount) VALUES(?,?,?,?,?)", u, old, x.Code, v.ID, n)); e != nil {
		return e
	}
	return s.event(ctx, t, "LevelChanged", "UserLevel", id(u), "level.changed.v1", "", map[string]any{"user_id": id(u), "from_level_code": old, "to_level_code": x.Code, "version": v.Version, "contribution_amount": n})
}

// Deliver acknowledges only after commit. A lost acknowledgement replays the original source.
func (s Service) Deliver(ctx context.Context, src order.Contributions) (bool, error) {
	f, ok, e := src.ClaimContribution(ctx)
	if e != nil || !ok {
		return false, e
	}
	if e = s.apply(ctx, f); e != nil {
		return true, e
	}
	return true, src.AckContribution(ctx, f.ID)
}
func (s Service) apply(ctx context.Context, f order.Contribution) error {
	if f.User == 0 || f.Source == "" || f.Order == "" || f.Amount == 0 || f.Kind != "PAID" && f.Kind != "REFUND" || f.Kind == "PAID" && f.Order != f.Source {
		return api.Invalid
	}
	return s.within(ctx, func(ctx context.Context, t *sql.Tx) error {
		v, e := current(ctx, t)
		if e != nil {
			return e
		}
		first := v.Rules.Rules[0]
		r, e := t.ExecContext(ctx, "INSERT INTO level_user(user_id,rule_version_id,level_code,level_name) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE user_id=user_id", f.User, v.ID, first.Code, first.Name)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n > 1 {
			return api.Conflict
		}
		var old string
		var before uint64
		if e = t.QueryRowContext(ctx, "SELECT level_code,contribution_amount FROM level_user WHERE user_id=? FOR UPDATE", f.User).Scan(&old, &before); e != nil {
			return e
		}
		var u uint64
		var orig, change string
		delta := id(f.Amount)
		if f.Kind == "REFUND" {
			delta = "-" + delta
		}
		e = t.QueryRowContext(ctx, "SELECT user_id,order_no,change_amount FROM level_contribution_ledger WHERE source_type=? AND source_no=?", f.Kind, f.Source).Scan(&u, &orig, &change)
		if e == nil {
			if f.User != u || f.Order != orig || delta != change {
				return api.Conflict
			}
			return nil
		}
		if e != sql.ErrNoRows {
			return e
		}
		var after uint64
		if f.Kind == "REFUND" {
			var net uint64
			if e = t.QueryRowContext(ctx, "SELECT COALESCE(SUM(change_amount),0) FROM level_contribution_ledger WHERE order_no=? AND user_id=?", f.Order, f.User).Scan(&net); e != nil {
				return e
			}
			if net < f.Amount || before < f.Amount {
				return api.Waiting
			}
			after = before - f.Amount
		} else {
			if math.MaxUint64-before < f.Amount {
				return api.Conflict
			}
			after = before + f.Amount
		}
		if e = one(t.ExecContext(ctx, "INSERT INTO level_contribution_ledger(user_id,source_type,source_no,order_no,change_amount,contribution_before,contribution_after,idempotency_key) VALUES(?,?,?,?,?,?,?,?)", f.User, f.Kind, f.Source, f.Order, delta, before, after, f.Kind+":"+f.Source)); e != nil {
			return e
		}
		return s.save(ctx, t, v, f.User, after, old)
	})
}
