package clientip

import (
	"net/http/httptest"
	"testing"
)

func TestTrustBoundaries(t *testing.T) {
	for _, tc := range []struct {
		peer, xff, want string
		trusted         []string
		bad             bool
	}{
		{"192.0.2.1:123", "203.0.113.9", "192.0.2.1", nil, false},
		{"10.0.0.1:123", "203.0.113.9, 10.0.0.2", "203.0.113.9", []string{"10.0.0.0/8"}, false},
		{"10.0.0.1:123", "spoof, 192.0.2.9", "192.0.2.9", []string{"10.0.0.0/8"}, false},
		{"10.0.0.1:123", "garbage", "", []string{"10.0.0.0/8"}, true},
		{"[::ffff:192.0.2.1]:123", "", "192.0.2.1", nil, false},
		{"[2001:db8::1]:123", "2001:db8:1::2", "2001:db8:1::2", []string{"2001:db8::/64"}, false},
		{"bad", "", "", nil, true},
	} {
		r, e := New(tc.trusted)
		if e != nil {
			t.Fatal(e)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("X-Forwarded-For", tc.xff)
		got, e := r.Resolve(req)
		if (e != nil) != tc.bad || got != tc.want {
			t.Fatalf("%+v got=%s err=%v", tc, got, e)
		}
	}
	if _, e := New([]string{"not-a-cidr"}); e == nil {
		t.Fatal("invalid CIDR accepted")
	}
}
