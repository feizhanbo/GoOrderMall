package domain

import (
	"testing"
	"time"
)

func TestCheckSchedule(t *testing.T) {
	start := Now()
	for _, tc := range []struct{ elapsed, wait int }{{0, 5}, {55, 5}, {60, 30}, {270, 30}, {300, 120}, {1740, 60}, {1800, 300}, {3600, 300}} {
		now := start.Add(time.Duration(tc.elapsed) * time.Second)
		if d := Next(start, now).Sub(now); d != time.Duration(tc.wait)*time.Second {
			t.Fatal(tc, d)
		}
	}
}
