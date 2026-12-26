package idempotency

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExactKeyValidation(t *testing.T) {
	for _, v := range []string{"A", "a", "é", "e", "key ", strings.Repeat("界", 128)} {
		if !validKey(Key{"scope", v}) {
			t.Fatalf("rejected %q", v)
		}
	}
	for _, v := range []string{"", string([]byte{255}), strings.Repeat("界", 129)} {
		if validKey(Key{"scope", v}) {
			t.Fatal("accepted invalid key")
		}
	}
}
func TestJSONComparisonPreservesIntegers(t *testing.T) {
	if equalJSON([]byte(`{"n":9007199254740992}`), []byte(`{"n":9007199254740993}`)) {
		t.Fatal("integer precision lost")
	}
	if !equalJSON([]byte(`{"b":2,"a":1}`), []byte(`{ "a":1, "b":2 }`)) {
		t.Fatal("object order changed equality")
	}
	if validResult(Result{"OK", json.RawMessage(`invalid`)}) {
		t.Fatal("accepted malformed JSON")
	}
}
