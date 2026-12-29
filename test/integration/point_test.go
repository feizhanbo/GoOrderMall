//go:build integration

package integration

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"math"
	"net/http/httptest"
	"ordersys/internal/inspection"
	"ordersys/internal/modules/point/api"
	"ordersys/internal/modules/point/application"
	db "ordersys/internal/modules/point/infrastructure"
	http "ordersys/internal/modules/point/transport/http"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/platform/migrate"
	"ordersys/internal/platform/recovery"
	"strings"
	"testing"
	"time"
)

func pointSetup(t *testing.T) (context.Context, application.Service) {
	d, _ := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	for _, cmd := range []string{"up", "up", "down", "up"} {
		if e := migrate.Run(ctx, d.DB, "../../migrations", cmd, io.Discard); e != nil {
			t.Fatal(cmd, e)
		}
	}
	return ctx, application.Service{Store: db.Store{DB: d.DB}, Timeout: 20 * time.Second}
}
func TestPointGrant(t *testing.T) {
	ctx, s := pointSetup(t)
	d := s.Store.DB
	r := api.Request{User: 1, Kind: "LOTTERY_REWARD", Source: "reward1", Key: "prize-1", Description: "抽奖奖励", Points: 100}
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		go func() { _, e := s.Grant(ctx, r); errs <- e }()
	}
	for i := 0; i < 12; i++ {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	v, e := s.Operation(ctx, r.Kind, r.Source, "GRANT")
	if e != nil || v.Balance != 100 {
		t.Fatal(v, e)
	}
	if x, e := s.Grant(ctx, r); e != nil || x.No != v.No {
		t.Fatal(x, e)
	}
	for _, change := range []func(*api.Request){func(q *api.Request) { q.User++ }, func(q *api.Request) { q.Points++ }, func(q *api.Request) { q.Key += "x" }, func(q *api.Request) { q.Source += "x" }} {
		q := r
		change(&q)
		if _, e = s.Grant(ctx, q); !errors.Is(e, api.ErrConflict) {
			t.Fatal(e)
		}
	}
	var count int
	if e = d.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE event_type='PointGranted'").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	exec := func(q string) {
		if _, e := d.ExecContext(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE TRIGGER fail_point BEFORE INSERT ON point_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rollback'")
	r.Key = "next"
	r.Source = "next"
	if _, e = s.Grant(ctx, r); e == nil {
		t.Fatal("missing rollback")
	}
	exec("DROP TRIGGER fail_point")
	if _, e = s.Operation(ctx, r.Kind, r.Source, "GRANT"); e != api.ErrMissing {
		t.Fatal(e)
	}
	if a, e := s.Account(ctx, 1); e != nil || a.Available != 100 || a.Earned != 100 {
		t.Fatal(a, e)
	}
	if a, e := s.Account(ctx, 2); e != nil || a.Available != 0 {
		t.Fatal(a, e)
	}
	g := gin.New()
	group := g.Group("/api/v1", func(c *gin.Context) {
		if c.GetHeader("test") == "yes" {
			c.Set("user_identity", user.Identity{UserID: 2})
		}
	})
	http.Register(group, s)
	for _, tc := range []struct {
		path string
		code int
		auth string
	}{{"account", 401, ""}, {"account", 200, "yes"}, {"ledgers", 200, "yes"}, {"ledgers?user_id=1", 400, "yes"}, {"ledgers?page_size=101", 400, "yes"}, {"account?user_id=1", 400, "yes"}} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/v1/points/"+tc.path, nil)
		req.Header.Set("test", tc.auth)
		g.ServeHTTP(w, req)
		if w.Code != tc.code || strings.Contains(w.Body.String(), v.No) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	r.Points = math.MaxInt64 - 100
	if _, e = s.Grant(ctx, r); e != nil {
		t.Fatal(e)
	}
	r.Key = "last"
	r.Source = "last"
	r.Points = 1
	if _, e = s.Grant(ctx, r); e != api.ErrOverflow {
		t.Fatal(e)
	}
	if page, e := s.Ledgers(ctx, 1, 1, 1); e != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Balance != math.MaxInt64 {
		t.Fatal(page, e)
	}
	checks, e := s.Store.PointPage(ctx, 0, 10)
	if e != nil || len(checks) != 2 || !checks[0].Valid {
		t.Fatal(checks, e)
	}
	exec("UPDATE point_account SET available_points=1 WHERE user_id=1")
	scan := inspection.Scanner{Points: s.Store, Timeout: s.Timeout, Journal: recovery.Store{DB: d, Timeout: s.Timeout}}
	if _, e = scan.Once(ctx, "point"); e != nil {
		t.Fatal(e)
	}
	if e = d.QueryRowContext(ctx, "SELECT COUNT(*) FROM inspection_issue WHERE rule_code='POINT_LEDGER'").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
