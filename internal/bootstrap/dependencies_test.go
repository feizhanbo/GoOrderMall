package bootstrap

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadinessDependencies(t *testing.T) {
	a := newAPIServer(testConfig(), quietLog())
	a.ready.Store(true)
	healthy := true
	a.check = func(context.Context) error {
		if !healthy {
			return errors.New("private")
		}
		return nil
	}
	for _, state := range []bool{true, false, true} {
		healthy = state
		w := httptest.NewRecorder()
		a.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/ready", nil))
		want := 200
		if !state {
			want = 503
		}
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	a.ready.Store(false)
	w := httptest.NewRecorder()
	a.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/ready", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
func TestDependencyBudgetAndClose(t *testing.T) {
	closed := 0
	d := &dependencies{checks: []func(context.Context) error{func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}, closers: []func() error{func() error { closed++; return nil }}}
	start := time.Now()
	if d.Check(context.Background(), 20*time.Millisecond) == nil {
		t.Fatal("timeout ignored")
	}
	if time.Since(start) > time.Second {
		t.Fatal("unbounded check")
	}
	d.Close()
	d.Close()
	if closed != 1 {
		t.Fatal(closed)
	}
}
