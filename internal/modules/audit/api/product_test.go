package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAuditTargetName(t *testing.T) {
	for _, n := range []int{128, 129, 255, 256} {
		raw, _ := json.Marshal(strings.Repeat("茶", n))
		fields := map[string]json.RawMessage{"name": raw}
		if snapshotValid("Product", fields) != (n <= 255) || snapshotValid("Category", fields) != (n <= 128) {
			t.Fatal(n)
		}
	}
}
