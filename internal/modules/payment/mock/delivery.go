package mock

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/shared/contract"
	"time"
)

type Delivery struct {
	Channel
	Origin, Key string
}

func (d Delivery) send(ctx context.Context, x Notice) (bool, bool) {
	n := domain.Notice{Order: x.Order, Payment: x.Payment, Trade: x.Trade, Amount: x.Amount, Currency: "CNY", Status: x.Status, Merchant: domain.Merchant, App: domain.App, Env: x.Environment, Event: x.Event, At: contract.Timestamp{Time: x.OccurredAt}}
	b, e := json.Marshal(n)
	if e != nil {
		return false, false
	}
	return d.post(ctx, domain.Path, b)
}
func (d Delivery) post(ctx context.Context, path string, b []byte) (bool, bool) {
	req, e := http.NewRequestWithContext(ctx, "POST", d.Origin+path, bytes.NewReader(b))
	if e != nil {
		return false, false
	}
	stamp := domain.Now().Format("2006-01-02T15:04:05.000Z")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mock-Timestamp", stamp)
	req.Header.Set("X-Mock-Signature", domain.SignPath(d.Key, stamp, path, b))
	client := http.Client{Timeout: d.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return false, true
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if e != nil || resp.StatusCode >= 500 {
		return false, true
	}
	if resp.StatusCode != 200 {
		return false, false
	}
	var ack struct{ Code string }
	if json.Unmarshal(data, &ack) != nil || ack.Code != "SUCCESS" {
		return false, true
	}
	return true, false
}
func (d Delivery) Once(ctx context.Context) (bool, error) {
	ctx, c := context.WithTimeout(ctx, 3*d.Timeout)
	defer c()
	token, e := domain.Number()
	if e != nil {
		return false, e
	}
	var op, no string
	var i, attempt int
	e = d.Within(ctx, func(t *sql.Tx) error {
		if err := t.QueryRowContext(ctx, "SELECT operation_no,payment_no,position_no,attempts FROM payment_mock_delivery WHERE status='PENDING' AND next_at<=UTC_TIMESTAMP(3) ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&op, &no, &i, &attempt); err != nil {
			return err
		}
		return db.One(t.ExecContext(ctx, "UPDATE payment_mock_delivery SET lease_token=?,next_at=? WHERE operation_no=?", token, domain.Now().Add(4*d.Timeout), op))
	})
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	list, e := d.Notices(ctx, no)
	if e != nil {
		return false, e
	}
	state := "PENDING"
	next := domain.Now()
	if len(list) == 0 {
		// Delayed successes are materialized by the provider query. Never fabricate success on close.
		var status string
		if e = d.DB.QueryRowContext(ctx, "SELECT status FROM payment_mock_channel WHERE payment_no=?", no).Scan(&status); e != nil {
			return false, e
		}
		if status == "CLOSED" {
			state = "CANCELLED"
		} else {
			next = next.Add(time.Second)
		}
	} else if i < len(list) {
		// Reserve a send before I/O so a crash cannot reset the attempt limit.
		if attempt >= 6 {
			return true, db.One(d.DB.ExecContext(ctx, "UPDATE payment_mock_delivery SET status='FAILED',lease_token=NULL WHERE operation_no=? AND lease_token=?", op, token))
		}
		if e = db.One(d.DB.ExecContext(ctx, "UPDATE payment_mock_delivery SET attempts=attempts+1 WHERE operation_no=? AND lease_token=?", op, token)); e != nil {
			return false, e
		}
		ok, retry := d.send(ctx, list[i])
		attempt++
		next = domain.Now()
		if ok {
			i++
			if i == len(list) {
				state = "DELIVERED"
			} else {
				attempt = 0
			}
		} else if !retry || attempt >= 6 {
			state = "FAILED"
		} else {
			next = next.Add(time.Duration([]int{5, 15, 30, 60, 120}[attempt-1]) * time.Second)
		}
	} else {
		return false, domain.Invalid
	}
	return true, db.One(d.DB.ExecContext(ctx, "UPDATE payment_mock_delivery SET position_no=?,attempts=?,status=?,next_at=?,lease_token=NULL WHERE operation_no=? AND lease_token=?", i, attempt, state, next, op, token))
}
