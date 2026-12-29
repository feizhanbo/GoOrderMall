package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	driver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	"ordersys/internal/config"
	"strconv"
	"strings"
	"time"
)

func Open(ctx context.Context, c config.MySQL) (*sqlx.DB, error) {
	return open(ctx, c, false)
}

// OpenText enables the driver's single round-trip text path for scalar
// parameters. Binary payloads still need native prepared statements.
func OpenText(ctx context.Context, c config.MySQL) (*sqlx.DB, error) {
	return open(ctx, c, true)
}
func open(ctx context.Context, c config.MySQL, text bool) (*sqlx.DB, error) {
	d := driver.NewConfig()
	d.InterpolateParams = text
	if text {
		d.Collation = "utf8mb4_general_ci"
	}
	d.Net = "tcp"
	d.Addr = c.Addr
	d.User = c.User
	d.Passwd = c.Password
	d.DBName = c.Database
	d.ParseTime = true
	d.Loc = time.UTC
	d.Timeout = c.DialTimeout
	d.ReadTimeout = c.ReadTimeout
	d.WriteTimeout = c.WriteTimeout
	d.Params = map[string]string{"default_storage_engine": "InnoDB", "time_zone": "'+00:00'", "sql_mode": "'STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION'"}
	connector, err := driver.NewConnector(d)
	if err != nil {
		return nil, errors.New("mysql connector configuration failed")
	}
	if text {
		connector = scalarConnector{connector}
	}
	db := sqlx.NewDb(sql.OpenDB(connector), "mysql")
	db.SetMaxOpenConns(c.MaxOpen)
	db.SetMaxIdleConns(c.MaxIdle)
	db.SetConnMaxLifetime(c.ConnMaxLifetime)
	fail := func(message string) (*sqlx.DB, error) { db.Close(); return nil, errors.New(message) }
	if err = db.PingContext(ctx); err != nil {
		return fail("mysql connection check failed")
	}
	var version string
	if err = db.GetContext(ctx, &version, "SELECT VERSION()"); err != nil {
		return fail("mysql version check failed")
	}
	if !SupportedVersion(version) {
		return fail("mysql requires version 8.0.12 or greater")
	}
	return db, nil
}
func SupportedVersion(version string) bool {
	if strings.Contains(strings.ToLower(version), "mariadb") {
		return false
	}
	parts := strings.SplitN(strings.SplitN(version, "-", 2)[0], ".", 4)
	if len(parts) != 3 {
		return false
	}
	var v [3]int
	for i, p := range parts {
		n, e := strconv.Atoi(p)
		if e != nil || n < 0 {
			return false
		}
		v[i] = n
	}
	return v[0] > 8 || (v[0] == 8 && (v[1] > 0 || (v[1] == 0 && v[2] >= 12)))
}

// StatementError exposes only a numeric server error, never credentials or SQL.
func StatementError(err error) error {
	var e *driver.MySQLError
	if errors.As(err, &e) {
		return fmt.Errorf("mysql statement failed (code %d)", e.Number)
	}
	return errors.New("mysql statement failed")
}

// RedactStatementError preserves error identity and server codes without SQL values.
func RedactStatementError(err error) error {
	var server *driver.MySQLError
	if errors.As(err, &server) {
		return &driver.MySQLError{Number: server.Number, SQLState: server.SQLState, Message: "statement rejected"}
	}
	return err
}
