package recovery

import (
	"testing"
)

func TestAction(t *testing.T) {
	for _, c := range []struct {
		state, last     string
		used, exhausted bool
		want            string
	}{
		{"FAILED", "retryable", false, true, "RETRY"},
		{"FAILED", "timeout", false, true, "RETRY"},
		{"FAILED", "permanent", false, true, "INVESTIGATE"},
		{"FAILED", "panic", false, true, "INVESTIGATE"},
		{"FAILED", "uncertain", false, true, "VERIFY"},
		{"FAILED", "attempts_exhausted", false, true, "INVESTIGATE"},
		{"FAILED", "retryable", true, true, "INVESTIGATE"},
		{"FAILED", "retryable", false, false, "INVESTIGATE"},
		{"DEAD", "invalid_event", false, true, "INVESTIGATE"},
		{"DEAD", "publish_failed", false, true, "RETRY"},
		{"RUNNING", "retryable", false, true, "WAIT"},
		{"PUBLISHING", "publish_failed", false, true, "WAIT"},
		{"SUCCEEDED", "", true, true, "NONE"},
	} {
		if got := action(c.state, c.last, c.used, c.exhausted, 4); got != c.want {
			t.Errorf("%+v got %s", c, got)
		}
	}
	if action("FAILED", "retryable", false, true, 4294967295) == "RETRY" {
		t.Fatal("overflow")
	}
}
func TestFilter(t *testing.T) {
	for _, raw := range []string{"source=BAD", "page=0", "page=1&page=2", "page_size=101", "extra=1", "page=18446744073709551615"} {
		if _, _, _, _, e := filter(raw); e == nil {
			t.Fatal(raw)
		}
	}
	p, n, off, src, e := filter("page=3&source=CONSUMER")
	if e != nil || p != 3 || n != 20 || off != 40 || src != "CONSUMER" {
		t.Fatal(p, n, off, src, e)
	}
}
