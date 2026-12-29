package domain

import (
	"ordersys/internal/modules/seckill/api"
	"testing"
	"time"
)

func TestActivityBoundary(t *testing.T) {
	var w api.Window
	w.Start.Time = time.UnixMilli(1000).UTC()
	w.End.Time = time.UnixMilli(2000).UTC()
	for ms, want := range map[int64]string{999: "PENDING", 1000: "OPEN", 1999: "OPEN", 2000: "CLOSED"} {
		if got := State(w, time.UnixMilli(ms)); got != want {
			t.Fatalf("%d: got %s", ms, got)
		}
	}
	if !Contains(w, w) {
		t.Fatal("identical window")
	}
	inner := w
	inner.Start.Time = w.Start.Add(-time.Millisecond)
	if Contains(w, inner) {
		t.Fatal("early start")
	}
}
