// Package migrate is a single-process Goose entry point. Callers serialize runs.
package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"sync"

	"github.com/pressly/goose/v3"
	mysqlplatform "ordersys/internal/platform/mysql"
)

var mutex sync.Mutex // Goose v3.15 uses process-wide dialect/logger settings.
func Run(ctx context.Context, db *sql.DB, dir, command string, out io.Writer) error {
	if command != "up" && command != "down" && command != "version" && command != "status" {
		return fmt.Errorf("unsupported migration command")
	}
	mutex.Lock()
	defer mutex.Unlock()
	if err := goose.SetDialect("mysql"); err != nil {
		return err
	}
	goose.SetLogger(goose.NopLogger())
	if command == "up" || command == "down" {
		if err := goose.RunContext(ctx, command, db, dir); err != nil {
			return fmt.Errorf("migration %s failed; inspect schema and goose_db_version before retry: %w", command, mysqlplatform.StatementError(err))
		}
	}
	version, err := goose.GetDBVersionContext(ctx, db)
	if err != nil {
		return mysqlplatform.StatementError(err)
	}
	if _, err = fmt.Fprintf(out, "version=%d\n", version); err != nil {
		return err
	}
	if command == "status" {
		migrations, err := goose.CollectMigrations(dir, 0, 9223372036854775807)
		if err != nil {
			return fmt.Errorf("read migration directory failed")
		}
		for _, m := range migrations {
			state := "pending"
			if m.Version <= version {
				state = "applied"
			}
			if _, err = fmt.Fprintf(out, "migration=%d state=%s\n", m.Version, state); err != nil {
				return err
			}
		}
	}
	return nil
}
