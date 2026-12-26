package mysql

import (
	"context"
	"errors"
	driver "github.com/go-sql-driver/mysql"
	"strings"
	"testing"
)

func TestRedactStatementError(t *testing.T) {
	original := &driver.MySQLError{Number: 1062, Message: "secret-request-value"}
	err := RedactStatementError(original)
	var got *driver.MySQLError
	if !errors.As(err, &got) || got.Number != 1062 || strings.Contains(err.Error(), "secret-request-value") {
		t.Fatal("server error was not safely preserved")
	}
	if original.Message != "secret-request-value" {
		t.Fatal("mutated original error")
	}
	if !errors.Is(RedactStatementError(context.Canceled), context.Canceled) {
		t.Fatal("lost cancellation")
	}
}
