// Package tasks owns durable task records, never business tables.
package tasks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mysqlplatform "ordersys/internal/platform/mysql"
	"time"
	"unicode/utf8"
)

const (
	Pending   = "PENDING"
	Running   = "RUNNING"
	RetryWait = "RETRY_WAIT"
	Succeeded = "SUCCEEDED"
	Failed    = "FAILED"
)

var ErrConflict = errors.New("task identity/content conflict")
var ErrLeaseLost = errors.New("task lease ownership lost")

type Task struct {
	ID                    uint64
	No, Key, Type, BizKey string
	Payload               json.RawMessage
	TraceID               string
	Status                string
	Attempts, MaxAttempts uint32
	NextRunAt             time.Time
	Owner                 string
	LockedUntil           *time.Time
	Version               uint64
	LastError             string
}
type Request struct {
	No, Key, Type, BizKey string
	Payload               json.RawMessage
	TraceID               string
	NextRunAt             time.Time
	MaxAttempts           uint32
}
type Writer struct {
	tx      *sql.Tx
	timeout time.Duration
}

func Bind(tx *sql.Tx, timeout time.Duration) (*Writer, error) {
	if tx == nil || timeout <= 0 {
		return nil, errors.New("task writer requires transaction and timeout")
	}
	return &Writer{tx, timeout}, nil
}
func validText(s string, max int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) > 0 && utf8.RuneCountInString(s) <= max
}
func fingerprint(r Request) ([32]byte, error) {
	var zero [32]byte
	if !validText(r.No, 64) || !validText(r.Key, 128) || !validText(r.Type, 64) || !validText(r.BizKey, 128) || !utf8.ValidString(r.TraceID) || utf8.RuneCountInString(r.TraceID) > 64 || r.MaxAttempts == 0 || r.NextRunAt.Year() < 1000 || r.NextRunAt.Year() > 9999 {
		return zero, errors.New("invalid task request")
	}
	d := json.NewDecoder(bytes.NewReader(r.Payload))
	d.UseNumber()
	var payload any
	if e := d.Decode(&payload); e != nil {
		return zero, errors.New("invalid task payload")
	}
	var trailing any
	if d.Decode(&trailing) != io.EOF {
		return zero, errors.New("invalid task payload")
	}
	body, e := json.Marshal([]any{r.Type, r.BizKey, payload})
	if e != nil {
		return zero, e
	}
	return sha256.Sum256(body), nil
}

const taskColumns = `id,task_no,task_key,task_type,biz_key,payload,COALESCE(trace_id,''),status,attempts,max_attempts,next_run_at,COALESCE(locked_by,''),locked_until,claim_version,COALESCE(last_error,'')`

func scan(row *sql.Row) (Task, error) {
	var t Task
	var payload []byte
	err := row.Scan(&t.ID, &t.No, &t.Key, &t.Type, &t.BizKey, &payload, &t.TraceID, &t.Status, &t.Attempts, &t.MaxAttempts, &t.NextRunAt, &t.Owner, &t.LockedUntil, &t.Version, &t.LastError)
	t.Payload = json.RawMessage(payload)
	if err != nil {
		return t, fmt.Errorf("read task: %w", mysqlplatform.RedactStatementError(err))
	}
	return t, nil
}

// Enqueue never commits. The caller rolls back its entire use case on error.
func (w *Writer) Enqueue(ctx context.Context, r Request) (Task, bool, error) {
	hash, err := fingerprint(r)
	if err != nil {
		return Task{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	res, err := w.tx.ExecContext(ctx, `INSERT INTO worker_tasks(task_no,task_key,task_type,biz_key,payload,request_hash,trace_id,max_attempts,next_run_at) VALUES(?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id`, r.No, []byte(r.Key), r.Type, r.BizKey, []byte(r.Payload), hash[:], r.TraceID, r.MaxAttempts, r.NextRunAt.UTC().Truncate(time.Millisecond))
	if err != nil {
		return Task{}, false, fmt.Errorf("enqueue task: %w", mysqlplatform.RedactStatementError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Task{}, false, err
	}
	if n != 0 && n != 1 {
		return Task{}, false, ErrConflict
	}
	// Fresh inserts already have a verified identity and content. Conflicts
	// still require comparing the stored fingerprint under lock.
	if n == 1 {
		id, e := res.LastInsertId()
		if e != nil || id <= 0 {
			return Task{}, false, ErrConflict
		}
		return Task{ID: uint64(id), No: r.No, Key: r.Key, Type: r.Type, BizKey: r.BizKey, Payload: append(json.RawMessage(nil), r.Payload...), TraceID: r.TraceID, Status: Pending, MaxAttempts: r.MaxAttempts, NextRunAt: r.NextRunAt.UTC().Truncate(time.Millisecond)}, true, nil
	}
	t, err := scan(w.tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM worker_tasks WHERE task_key=? FOR UPDATE`, []byte(r.Key)))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, false, ErrConflict
	}
	if err != nil {
		return Task{}, false, err
	}
	var existing []byte
	if err = w.tx.QueryRowContext(ctx, `SELECT request_hash FROM worker_tasks WHERE id=?`, t.ID).Scan(&existing); err != nil {
		return Task{}, false, mysqlplatform.RedactStatementError(err)
	}
	if !bytes.Equal(existing, hash[:]) {
		return Task{}, false, ErrConflict
	}
	// A caller's proposed number must not belong to another task, even on key replay.
	var collision int
	if err = w.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM worker_tasks WHERE task_no=? AND id<>?`, r.No, t.ID).Scan(&collision); err != nil {
		return Task{}, false, mysqlplatform.RedactStatementError(err)
	}
	if collision != 0 {
		return Task{}, false, ErrConflict
	}
	return t, n == 1, nil
}

type Store struct {
	DB      *sql.DB
	Timeout time.Duration
}

func (s Store) ReadByKey(ctx context.Context, key string) (Task, error) {
	if s.DB == nil || s.Timeout <= 0 || !validText(key, 128) {
		return Task{}, errors.New("invalid task query")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return scan(s.DB.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM worker_tasks WHERE task_key=?`, []byte(key)))
}
func (s Store) ReadByNo(ctx context.Context, no string) (Task, error) {
	if s.DB == nil || s.Timeout <= 0 || !validText(no, 64) {
		return Task{}, errors.New("invalid task query")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return scan(s.DB.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM worker_tasks WHERE task_no=?`, no))
}

// Capture counts the original delivery as attempt one. The task and its
// initial failure are invisible until the same transaction commits.
func (s Store) Capture(ctx context.Context, r Request, retry bool, category string) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	w, err := Bind(tx, s.Timeout)
	if err != nil {
		return err
	}
	t, fresh, err := w.Enqueue(ctx, r)
	if err != nil {
		return err
	}
	if fresh {
		state := Failed
		if retry && r.MaxAttempts > 1 {
			state = RetryWait
		}
		switch category {
		case "invalid_event", "permanent", "retryable", "timeout", "uncertain":
		default:
			category = "unclassified"
		}
		if err = affected(tx.ExecContext(ctx, "UPDATE worker_tasks SET attempts=1,status=?,last_error=? WHERE id=? AND status='PENDING'", state, category, t.ID)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
