package tasks

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackoffAndClassification(t *testing.T) {
	for _, c := range []struct {
		n    uint32
		want time.Duration
	}{{1, time.Second}, {2, 2 * time.Second}, {10, time.Minute}, {^uint32(0), time.Minute}} {
		if got := Backoff(c.n, time.Second, time.Minute); got != c.want {
			t.Fatal(c, got)
		}
	}
	for _, c := range []struct {
		err   error
		retry bool
		code  string
	}{{Retryable(errors.New("secret")), true, "retryable"}, {Permanent(context.DeadlineExceeded), false, "permanent"}, {context.DeadlineExceeded, true, "timeout"}, {errors.New("secret"), false, "unclassified"}} {
		retry, code := classify(c.err)
		if retry != c.retry || code != c.code {
			t.Fatal(c, retry, code)
		}
	}
	err := invoke(context.Background(), func(context.Context, Task) error { panic("sensitive") }, Task{})
	retry, code := classify(err)
	if retry || code != "panic" {
		t.Fatal(err)
	}
}
