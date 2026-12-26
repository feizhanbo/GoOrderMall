package mock

import (
	"context"
	"database/sql"
	"time"
)

// Notice is stable across delivery attempts and excludes transport credentials.
type Notice struct {
	Event, Trade, Payment, Order, Environment, Status string
	Amount                                            uint64
	OccurredAt                                        time.Time
}

func (c Channel) Notices(ctx context.Context, no string) ([]Notice, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	var n Notice
	var req string
	var scenario sql.NullString
	e := c.DB.QueryRowContext(ctx, "SELECT request_no,payment_no,order_no,environment,status,amount,occurred_at,scenario FROM payment_mock_channel WHERE payment_no=? AND environment=?", no, c.Env).Scan(&req, &n.Payment, &n.Order, &n.Environment, &n.Status, &n.Amount, &n.OccurredAt, &scenario)
	if e != nil {
		return nil, e
	}
	if scenario.String == "DROP" || n.Status != "SUCCEEDED" && n.Status != "FAILED" {
		return nil, nil
	}
	n.Trade = "T" + req
	n.Event = "E" + req
	other := n
	switch scenario.String {
	case "DUPLICATE":
		return []Notice{n, n}, nil
	case "OUT_OF_ORDER":
		other.Event = "P" + req
		other.Status = "PROCESSING"
	case "DOUBLE_CHARGE":
		other.Event = "D" + req
		other.Trade = "X" + req
	default:
		return []Notice{n}, nil
	}
	return []Notice{n, other}, nil
}
