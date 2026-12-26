// Package idempotency provides transaction-bound request deduplication.
package idempotency

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	mysqlplatform "ordersys/internal/platform/mysql"

	"ordersys/internal/shared/contract"
	"time"
	"unicode/utf8"
)

const InProgress = "IN_PROGRESS"
const Completed = "COMPLETED"

var ErrState = errors.New("idempotency state transition rejected")

type Key struct{ Scope, Value string }
type Result struct {
	Code string
	Body json.RawMessage
}
type Record struct {
	Hash      [32]byte
	Status    string
	Result    Result
	ExpiresAt time.Time
}
type Request struct {
	Key       Key
	Hash      [32]byte
	Anchor    Result
	ExpiresAt time.Time
}
type Store struct {
	tx      *sql.Tx
	timeout time.Duration
}

func Bind(tx *sql.Tx, timeout time.Duration) (*Store, error) {
	if tx == nil || timeout <= 0 {
		return nil, errors.New("idempotency requires transaction and positive timeout")
	}
	return &Store{tx, timeout}, nil
}
func validKey(k Key) bool {
	for _, s := range []string{k.Scope, k.Value} {
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) < 1 || utf8.RuneCountInString(s) > 128 {
			return false
		}
	}
	return true
}
func validResult(r Result) bool {
	return utf8.ValidString(r.Code) && utf8.RuneCountInString(r.Code) > 0 && utf8.RuneCountInString(r.Code) <= 64 && json.Valid(r.Body)
}

// Acquire returns fresh=false for a committed existing request, including expired records.
// The caller must roll back the whole use case on any error.
func (s *Store) Acquire(ctx context.Context, r Request) (Record, bool, error) {
	if !validKey(r.Key) || !validResult(r.Anchor) || r.ExpiresAt.Year() < 1000 || r.ExpiresAt.Year() > 9999 {
		return Record{}, false, contract.CommonError("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	res, err := s.tx.ExecContext(ctx, `INSERT INTO idempotent_records(scope,idempotency_key,request_hash,status,response_code,response_body,expires_at) VALUES(?,?,?,'IN_PROGRESS',?,?,?) ON DUPLICATE KEY UPDATE id=id`, []byte(r.Key.Scope), []byte(r.Key.Value), r.Hash[:], r.Anchor.Code, []byte(r.Anchor.Body), r.ExpiresAt.UTC().Truncate(time.Millisecond))
	if err != nil {
		return Record{}, false, fmt.Errorf("acquire idempotency: %w", mysqlplatform.RedactStatementError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Record{}, false, err
	}
	if n != 0 && n != 1 {
		return Record{}, false, ErrState
	}
	fresh := n == 1
	record, err := scan(s.tx.QueryRowContext(ctx, selectRecord+` WHERE scope=? AND idempotency_key=? FOR UPDATE`, []byte(r.Key.Scope), []byte(r.Key.Value)))
	if err != nil {
		return Record{}, false, err
	}
	if record.Hash != r.Hash {
		return Record{}, false, contract.CommonError("IDEMPOTENCY_CONFLICT")
	}
	return record, fresh, nil
}

const selectRecord = `SELECT request_hash,status,response_code,response_body,expires_at FROM idempotent_records`

func scan(row *sql.Row) (Record, error) {
	var r Record
	var hash, body []byte
	var code sql.NullString
	if err := row.Scan(&hash, &r.Status, &code, &body, &r.ExpiresAt); err != nil {
		return r, fmt.Errorf("read idempotency: %w", mysqlplatform.RedactStatementError(err))
	}
	if len(hash) != 32 || (r.Status != InProgress && r.Status != Completed) {
		return r, ErrState
	}
	copy(r.Hash[:], hash)
	r.Result = Result{code.String, json.RawMessage(body)}
	return r, nil
}
func (s *Store) Complete(ctx context.Context, k Key, hash [32]byte, result Result) error {
	if !validKey(k) || !validResult(result) {
		return contract.CommonError("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	current, err := scan(s.tx.QueryRowContext(ctx, selectRecord+` WHERE scope=? AND idempotency_key=? FOR UPDATE`, []byte(k.Scope), []byte(k.Value)))
	if err != nil {
		return err
	}
	if current.Hash != hash {
		return contract.CommonError("IDEMPOTENCY_CONFLICT")
	}
	if current.Status == Completed {
		if current.Result.Code == result.Code && equalJSON(current.Result.Body, result.Body) {
			return nil
		}
		return ErrState
	}
	res, err := s.tx.ExecContext(ctx, `UPDATE idempotent_records SET status='COMPLETED',response_code=?,response_body=? WHERE scope=? AND idempotency_key=? AND request_hash=? AND status='IN_PROGRESS'`, result.Code, []byte(result.Body), []byte(k.Scope), []byte(k.Value), hash[:])
	if err != nil {
		return fmt.Errorf("complete idempotency: %w", mysqlplatform.RedactStatementError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrState
	}
	return nil
}
func equalJSON(a, b []byte) bool {
	var x, y any
	da := json.NewDecoder(bytes.NewReader(a))
	da.UseNumber()
	db := json.NewDecoder(bytes.NewReader(b))
	db.UseNumber()
	if da.Decode(&x) != nil || db.Decode(&y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return bytes.Equal(ax, by)
}
func Read(ctx context.Context, db *sql.DB, timeout time.Duration, k Key) (Record, error) {
	if db == nil || timeout <= 0 || !validKey(k) {
		return Record{}, contract.CommonError("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return scan(db.QueryRowContext(ctx, selectRecord+` WHERE scope=? AND idempotency_key=?`, []byte(k.Scope), []byte(k.Value)))
}
