package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJSONLoggingConcurrentAndFiltered(t *testing.T) {
	var out bytes.Buffer
	l := New(&out, "info", "api")
	l.Log("debug", "hidden", nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Log("info", "hello\nworld", map[string]interface{}{"service": "cannot override", "status": 200})
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 50 {
		t.Fatalf("got %d complete records", len(lines))
	}
	for _, line := range lines {
		var r map[string]interface{}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r["service"] != "api" || r["level"] != "info" || r["message"] != "hello\nworld" {
			t.Fatalf("bad record: %v", r)
		}
		stamp := r["time"].(string)
		if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil || !strings.HasSuffix(stamp, "Z") {
			t.Fatalf("not UTC: %q", stamp)
		}
	}
}

func TestUnencodableFieldsDoNotLeak(t *testing.T) {
	var out bytes.Buffer
	New(&out, "info", "worker").Log("error", "private payload", map[string]interface{}{"bad": make(chan int)})
	if !json.Valid(bytes.TrimSpace(out.Bytes())) || strings.Contains(out.String(), "private payload") || !strings.Contains(out.String(), "log encoding failed") {
		t.Fatal(out.String())
	}
}
