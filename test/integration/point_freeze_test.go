//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"ordersys/internal/modules/point/api"
	"testing"
)

func TestPointFreeze(t *testing.T) {
	ctx, s := pointSetup(t)
	if _, e := s.Grant(ctx, api.Request{User: 7, Kind: "LOTTERY_REWARD", Source: "reward", Points: 100, Description: "奖励", Key: "grant"}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Freeze(ctx, 7, "too-much", 101); e != api.ErrInsufficient {
		t.Fatal(e)
	}
	if _, e := s.ByOrder(ctx, "too-much"); e != api.ErrMissing {
		t.Fatal(e)
	}
	type result struct {
		v api.Reservation
		e error
	}
	ch := make(chan result, 12)
	for i := 0; i < 12; i++ {
		go func(i int) { v, e := s.Freeze(ctx, 7, fmt.Sprint("ord", i), 60); ch <- result{v, e} }(i)
	}
	var win api.Reservation
	wins := 0
	for i := 0; i < 12; i++ {
		r := <-ch
		if r.e == nil {
			wins++
			win = r.v
		} else if r.e != api.ErrInsufficient {
			t.Fatal(r.e)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	if v, e := s.Freeze(ctx, 7, win.Order, 60); e != nil || v != win {
		t.Fatal(v, e)
	}
	if _, e := s.Freeze(ctx, 7, win.Order, 59); e != api.ErrConflict {
		t.Fatal(e)
	}
	if _, e := s.Freeze(ctx, 8, win.Order, 60); e != api.ErrConflict {
		t.Fatal(e)
	}
	lost, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.Freeze(lost, 7, win.Order, 60); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if v, e := s.ByOrder(ctx, win.Order); e != nil || v != win {
		t.Fatal(v, e)
	}
	exec := func(q string) {
		if _, e := s.Store.DB.ExecContext(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	for _, table := range []string{"point_ledger", "outbox_events"} {
		exec("CREATE TRIGGER fail_terminal BEFORE INSERT ON " + table + " FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rollback'")
		if _, e := s.Consume(ctx, win.No); e == nil {
			t.Fatal(table)
		}
		exec("DROP TRIGGER fail_terminal")
		if v, e := s.ByOrder(ctx, win.Order); v != win || e != nil {
			t.Fatal(v, e)
		}
		if a, e := s.Account(ctx, 7); e != nil || a.Available != 40 || a.Frozen != 60 || a.Spent != 0 {
			t.Fatal(a, e)
		}
	}
	go func() { v, e := s.Consume(ctx, win.No); ch <- result{v, e} }()
	go func() { v, e := s.Release(ctx, win.No); ch <- result{v, e} }()
	x, y := <-ch, <-ch
	if x.e != nil {
		x, y = y, x
	}
	if x.e != nil || y.e != api.ErrConflict {
		t.Fatal(x, y)
	}
	retry, other := s.Consume, s.Release
	if x.v.Status == "RELEASED" {
		retry, other = other, retry
	}
	if v, e := retry(ctx, win.No); e != nil || v != x.v {
		t.Fatal(v, e)
	}
	if v, e := s.Freeze(ctx, 7, win.Order, 60); v != x.v || e != nil {
		t.Fatal(v, e)
	}
	second, e := s.Freeze(ctx, 7, "other", 40)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = other(ctx, second.No); e != nil {
		t.Fatal(e)
	}
	a, e := s.Account(ctx, 7)
	if e != nil || a.Frozen != 0 || a.Earned != 100 || a.Spent+a.Available != 100 || a.Spent != xSpent(x.v.Status) {
		t.Fatal(a, e)
	}
	var n int
	if e = s.Store.DB.QueryRowContext(ctx, "SELECT COUNT(DISTINCT event_type) FROM outbox_events WHERE producer='point'").Scan(&n); e != nil || n != 3 {
		t.Fatal(n, e)
	}
	if e = s.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE producer='point'").Scan(&n); e != nil || n != 3 {
		t.Fatal(n, e)
	}
	if p, e := s.Ledgers(ctx, 7, 1, 20); e != nil || p.Total != 5 || p.Items[3].Balance != 100 {
		t.Fatal(p, e)
	}
	if v, e := s.Store.PointPage(ctx, 0, 20); e != nil || len(v) != 1 || !v[0].Valid {
		t.Fatal(v, e)
	}
}
func xSpent(status string) int64 {
	if status == "CONSUMED" {
		return 60
	}
	return 40
}
