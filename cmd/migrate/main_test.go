package main

import (
	"bytes"
	"testing"
)

func TestInvalidCommandDoesNotConnect(t *testing.T) {
	for _, args := range [][]string{nil, {"reset"}, {"-timeout", "0s", "up"}, {"up", "extra"}} {
		var out bytes.Buffer
		if run(args, &out) != 1 || out.Len() == 0 {
			t.Fatalf("invalid migration invocation accepted: %v", args)
		}
	}
}
