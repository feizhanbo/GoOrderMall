package tasks

import (
	"strings"
	"testing"
	"time"
)

func TestFingerprint(t *testing.T) {
	r := Request{No: "1", Key: "Key ", Type: "test", BizKey: "biz", MaxAttempts: 1, NextRunAt: time.Now(), Payload: []byte(`{"a":18446744073709551615,"b":1}`)}
	a, e := fingerprint(r)
	if e != nil {
		t.Fatal(e)
	}
	r.Payload = []byte(`{ "b":1,"a":18446744073709551615 }`)
	b, e := fingerprint(r)
	if e != nil || a != b {
		t.Fatal("object order changed content hash", e)
	}
	r.Payload = []byte(`{"a":18446744073709551614,"b":1}`)
	b, e = fingerprint(r)
	if e != nil || a == b {
		t.Fatal("integer precision lost", e)
	}
	r.Key = strings.Repeat("界", 129)
	if _, e = fingerprint(r); e == nil {
		t.Fatal("oversized key accepted")
	}
}
