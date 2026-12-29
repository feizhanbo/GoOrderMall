package mysql

import (
	"context"
	"database/sql/driver"
	"errors"
)

// Forward context cancellation, transaction isolation and pool lifecycle
// methods when adapting the pinned go-sql-driver/mysql connection.
type mysqlConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.NamedValueChecker
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}
type scalarConnector struct{ driver.Connector }

func (c scalarConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, e := c.Connector.Connect(ctx)
	if e != nil {
		return nil, e
	}
	base, ok := conn.(mysqlConn)
	if !ok {
		conn.Close()
		return nil, errors.New("mysql connection lacks required interfaces")
	}
	return scalarConn{base}, nil
}

type scalarConn struct{ mysqlConn }

// Interpolated []byte becomes _binary, which MySQL rejects for JSON.
// ErrSkip delegates the original statement to database/sql for preparation.
func (c scalarConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	for _, a := range args {
		if _, ok := a.Value.([]byte); ok {
			return nil, driver.ErrSkip
		}
	}
	return c.mysqlConn.ExecContext(ctx, q, args)
}
