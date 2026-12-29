package domain

import (
	"testing"
	"time"
)

func TestCloseBoundary(t *testing.T) {
	now := time.UnixMilli(1000000)
	before := now.Add(-time.Millisecond)
	if Due(before, now) || !Due(now, now) || !Due(now.Add(time.Millisecond), now) {
		t.Fatal("deadline")
	}
	if !Recoverable("TIMEOUT", "NONE", before, now, true, true) || Recoverable("TIMEOUT", "NONE", now, now, true, true) || Recoverable("USER_CANCEL", "NONE", before, now, true, true) || Recoverable("TIMEOUT", "STARTED", before, now, true, true) || Recoverable("TIMEOUT", "NONE", before, now, true, false) || Recoverable("TIMEOUT", "NONE", before, now, false, true) {
		t.Fatal("timeout recovery")
	}
}
