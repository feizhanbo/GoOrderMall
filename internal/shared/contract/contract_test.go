package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestIntegerBoundaries(t *testing.T) {
	if n, e := Add(math.MaxUint64, 0); e != nil || n != math.MaxUint64 {
		t.Fatal(n, e)
	}
	for _, f := range []func() (uint64, error){func() (uint64, error) { return Add(math.MaxUint64, 1) }, func() (uint64, error) { return Sub(0, 1) }, func() (uint64, error) { return Multiply(math.MaxUint64, 2) }} {
		if _, e := f(); e == nil {
			t.Fatal("expected overflow")
		}
	}
	if n, e := Sub(math.MaxUint64, math.MaxUint64); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	for _, p := range [][2]int64{{math.MaxInt64, 1}, {math.MinInt64, -1}} {
		if _, e := AddSigned(p[0], p[1]); e == nil {
			t.Fatal("signed overflow accepted")
		}
	}
	if n, e := AddSigned(math.MinInt64, math.MaxInt64); e != nil || n != -1 {
		t.Fatal(n, e)
	}
	b, e := json.Marshal(struct {
		ID     ID    `json:"id"`
		Amount Money `json:"amount"`
	}{"18446744073709551615", Money(math.MaxUint64)})
	if e != nil || string(b) != `{"id":"18446744073709551615","amount":18446744073709551615}` {
		t.Fatal(string(b), e)
	}
	var id ID
	if json.Unmarshal([]byte(`null`), &id) == nil {
		t.Fatal("null ID accepted")
	}
	if json.Unmarshal([]byte(`123`), &id) == nil {
		t.Fatal("numeric ID accepted")
	}
}
func TestPagination(t *testing.T) {
	p, s, o, e := Pagination(nil, nil, 100)
	if e != nil || p != 1 || s != 20 || o != 0 {
		t.Fatal(p, s, o, e)
	}
	for _, v := range [][3]uint64{{0, 20, 100}, {1, 0, 100}, {1, 101, 100}, {math.MaxUint64, 20, 100}, {1, 20, 0}} {
		if _, _, _, e := Pagination(&v[0], &v[1], v[2]); e == nil {
			t.Fatal(v)
		}
	}
	p, s = 3, 50
	if _, _, o, e = Pagination(&p, &s, 100); e != nil || o != 100 {
		t.Fatal(o, e)
	}
}
func TestTimestamp(t *testing.T) {
	var stamp Timestamp
	if e := json.Unmarshal([]byte(`"2026-11-11T08:00:00.123999+08:00"`), &stamp); e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(stamp)
	if e != nil || string(b) != `"2026-11-11T00:00:00.123Z"` {
		t.Fatal(string(b), e)
	}
	for _, s := range []string{`null`, `"2026-11-11T00:00:00"`, `"bad"`, `"2026-02-30T00:00:00Z"`} {
		if json.Unmarshal([]byte(s), &stamp) == nil {
			t.Fatal(s)
		}
	}
	if _, e := json.Marshal(Timestamp{}); e == nil {
		t.Fatal("zero accepted")
	}
}
func TestErrorMappingAndSuccess(t *testing.T) {
	at := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	for code, want := range map[string]int{"VALIDATION_ERROR": 400, "UNAUTHORIZED": 401, "FORBIDDEN": 403, "RESOURCE_NOT_FOUND": 404, "IDEMPOTENCY_CONFLICT": 409, "RATE_LIMITED": 429, "DEPENDENCY_TIMEOUT": 504, "SYSTEM_BUSY": 503, "INTERNAL_ERROR": 500} {
		status, f := ErrorResponse(fmt.Errorf("secret: %w", CommonError(code)), "req", at)
		if status != want || f.Code != code {
			t.Fatal(status, f)
		}
	}
	for _, err := range []error{errors.New("password SQL secret"), CommonError("UNKNOWN"), nil} {
		status, f := ErrorResponse(err, "req", at)
		b, _ := json.Marshal(f)
		if status != 500 || strings.Contains(string(b), "secret") || f.Code != "INTERNAL_ERROR" {
			t.Fatal(string(b))
		}
	}
	b, e := json.Marshal(OK(Page[ID]{Items: []ID{}, Page: 1, PageSize: 20}, "req", at))
	if e != nil || !strings.Contains(string(b), `"items":[]`) {
		t.Fatal(string(b), e)
	}
}
