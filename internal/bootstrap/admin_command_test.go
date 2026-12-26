package bootstrap

import (
	"bytes"
	"context"
	"testing"
)

func TestAdminCommandRejectsSecretFlags(t *testing.T) {
	for _, args := range [][]string{{"-password", "private"}, {"-token", "private"}, {"-operation", "unknown"}, {"-operation", "status-set", "-target-id", "01", "-status", "NORMAL"}} {
		var out bytes.Buffer
		called := false
		code := AdminCommand(context.Background(), args, &out, func(string) (string, error) { called = true; return "", nil })
		if code == 0 || called || bytes.Contains(out.Bytes(), []byte("private")) {
			t.Fatal("invalid input escaped boundary")
		}
	}
}
