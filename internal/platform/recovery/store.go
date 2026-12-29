// Package recovery manages platform tasks only. Business handlers own all domain writes.
package recovery

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/outbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
)

type Store struct {
	DB      *sql.DB
	Timeout time.Duration
}
type Task struct {
	No       string              `json:"task_no"`
	Source   string              `json:"source"`
	Original string              `json:"original_no"`
	Type     string              `json:"task_type"`
	Biz      string              `json:"biz_key"`
	Status   string              `json:"status"`
	Attempts uint64              `json:"attempts"`
	Last     string              `json:"last_error"`
	Next     string              `json:"next_action"`
	At       *contract.Timestamp `json:"next_run_at,omitempty"`
	Created  contract.Timestamp  `json:"created_at"`
}
type Page struct {
	Items []Task `json:"items"`
	Page  uint64 `json:"page"`
	Size  uint64 `json:"page_size"`
	Total uint64 `json:"total"`
}
type Actor struct {
	ID                          uint64
	Key, Reason, Request, Trace string
}

var ErrConflict = errors.New("retry identity conflict")
var ErrBlocked = errors.New("task retry forbidden")

// The locator is independent of arbitrary UTF-8 producer numbers. Only failed
// records and their subsequent authorized executions enter this projection.
const projection = ` FROM (
 SELECT CONVERT(CONCAT('T',w.id) USING ascii) COLLATE ascii_bin no, IF(LEFT(w.task_type,3)='mq.','CONSUMER','WORKER') source_kind,
 w.task_no original_no,w.task_type,w.biz_key,w.status,w.attempts,w.last_error,w.next_run_at,w.created_at,
 w.attempts>=w.max_attempts exhausted
 FROM worker_tasks w WHERE w.status='FAILED' OR EXISTS (SELECT 1 FROM task_retry_authorization a WHERE a.task_no=CONVERT(CONCAT('T',w.id) USING ascii) COLLATE ascii_bin)
 UNION ALL
 SELECT CONVERT(CONCAT('O',o.id) USING ascii) COLLATE ascii_bin,'OUTBOX',o.event_id,o.event_type,o.aggregate_id,o.status,o.claim_version,o.last_error,o.next_retry_at,o.created_at,1
 FROM outbox_events o WHERE o.status='DEAD' OR EXISTS (SELECT 1 FROM task_retry_authorization a WHERE a.task_no=CONVERT(CONCAT('O',o.id) USING ascii) COLLATE ascii_bin)
 ) f LEFT JOIN task_retry_authorization a ON a.task_no=f.no `
const columns = `SELECT f.no,source_kind,original_no,task_type,biz_key,status,attempts,COALESCE(last_error,''),next_run_at,f.created_at,exhausted,a.id IS NOT NULL `

func action(status, reason string, used, exhausted bool, attempts uint64) string {
	switch status {
	case "PUBLISHED", "SUCCEEDED":
		return "NONE"
	case "FAILED", "DEAD":
		if reason == "uncertain" {
			return "VERIFY"
		}
		if !used && exhausted && attempts < 4294967295 && ((status == "DEAD" && reason == "publish_failed") || (status == "FAILED" && (reason == "retryable" || reason == "timeout"))) {
			return "RETRY"
		}
		return "INVESTIGATE"
	default:
		return "WAIT"
	}
}
func scan(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var at sql.NullTime
	var exhausted, used bool
	err := row.Scan(&t.No, &t.Source, &t.Original, &t.Type, &t.Biz, &t.Status, &t.Attempts, &t.Last, &at, &t.Created.Time, &exhausted, &used)
	if err != nil {
		return Task{}, err
	}
	switch t.Last {
	case "invalid_event", "publish_failed", "retryable", "permanent", "panic", "timeout", "attempts_exhausted", "uncertain", "unclassified", "manual_retry", "":
	default:
		t.Last = "unclassified"
	}
	t.Next = action(t.Status, t.Last, used, exhausted, t.Attempts)
	if at.Valid && (t.Status == "RETRY_WAIT" || t.Status == "PENDING") {
		t.At = &contract.Timestamp{Time: at.Time}
	}
	return t, nil
}

func (s Store) List(ctx context.Context, p, size, offset uint64, source string) (Page, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	page := Page{Items: []Task{}, Page: p, Size: size}
	from := projection + " WHERE (?='' OR f.source_kind=?)"
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*)"+from, source, source).Scan(&page.Total); err != nil {
		return Page{}, err
	}
	rows, err := tx.QueryContext(ctx, columns+from+" ORDER BY f.created_at DESC,f.no DESC LIMIT ? OFFSET ?", source, source, size, offset)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	for rows.Next() {
		item, e := scan(rows)
		if e != nil {
			return Page{}, e
		}
		page.Items = append(page.Items, item)
	}
	if err = rows.Err(); err != nil {
		return Page{}, err
	}
	return page, tx.Commit()
}

func (s Store) Detail(ctx context.Context, no string) (Task, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return scan(s.DB.QueryRowContext(ctx, columns+projection+" WHERE f.no=?", no))
}

// Retry locks exactly one platform row. Both uniqueness constraints and the
// audit outbox participate in this transaction, including on concurrent clicks.
func (s Store) Retry(ctx context.Context, no string, a Actor) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if !locator.MatchString(no) || !uuid.MatchString(a.Key) || a.ID == 0 || strings.TrimSpace(a.Reason) == "" || len([]rune(a.Reason)) > 500 {
		return false, ErrBlocked
	}
	id, err := strconv.ParseUint(no[1:], 10, 64)
	if err != nil {
		return false, sql.ErrNoRows
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	query := "SELECT status,COALESCE(last_error,''),attempts,attempts>=max_attempts FROM worker_tasks WHERE id=? FOR UPDATE"
	update := "UPDATE worker_tasks SET status='RETRY_WAIT',next_run_at=UTC_TIMESTAMP(3),max_attempts=attempts+1 WHERE id=? AND status='FAILED' AND attempts=max_attempts"
	if no[0] == 'O' {
		query = "SELECT status,COALESCE(last_error,''),retry_count,1 FROM outbox_events WHERE id=? FOR UPDATE"
		update = "UPDATE outbox_events SET status='RETRY_WAIT',next_retry_at=UTC_TIMESTAMP(3),last_error='manual_retry' WHERE id=? AND status='DEAD'"
	}
	var state, last string
	var attempts uint64
	var exhausted bool
	if err = tx.QueryRowContext(ctx, query, id).Scan(&state, &last, &attempts, &exhausted); err != nil {
		return false, err
	}
	digest := sha256.Sum256([]byte(no + "\x00" + a.Reason))
	var old []byte
	err = tx.QueryRowContext(ctx, "SELECT request_hash FROM task_retry_authorization WHERE admin_id=? AND idempotency_key=?", a.ID, a.Key).Scan(&old)
	if err == nil {
		if !bytes.Equal(old, digest[:]) {
			return false, ErrConflict
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if action(state, last, false, exhausted, attempts) != "RETRY" {
		return false, ErrBlocked
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO task_retry_authorization(task_no,admin_id,idempotency_key,request_hash,created_at) VALUES(?,?,?,?,UTC_TIMESTAMP(3))", no, a.ID, a.Key, digest[:])
	if err != nil {
		var dbErr *mysql.MySQLError
		if errors.As(err, &dbErr) && dbErr.Number == 1062 {
			return false, ErrConflict
		}
		return false, err
	}
	op, err := result.LastInsertId()
	if err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, update, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, ErrBlocked
	}
	if err = s.record(ctx, tx, a, no, op); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s Store) record(ctx context.Context, tx *sql.Tx, a Actor, no string, op int64) error {
	return s.auditAction(ctx, tx, a, op, "task.retry", "TaskRetry", map[string]string{"task_no": no})
}
func (s Store) auditAction(ctx context.Context, tx *sql.Tx, a Actor, op int64, action, targetType string, snapshot map[string]string) error {
	actor := contract.ID(strconv.FormatUint(a.ID, 10))
	target := contract.ID(strconv.FormatInt(op, 10))
	after, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	body, err := json.Marshal(audit.Payload{OperatorType: "ADMIN", OperatorID: &actor, Module: "tasks", Action: action, TargetType: targetType, TargetID: target, Reason: a.Reason, RequestID: a.Request, Before: json.RawMessage("null"), After: after})
	if err != nil {
		return err
	}
	var b [16]byte
	if _, err = rand.Read(b[:]); err != nil {
		return err
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	e := event.Envelope{EventID: fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), Producer: "tasks", EventType: "AdminOperationRecorded", EventVersion: 1, AggregateType: targetType, AggregateID: target, TraceID: a.Trace, OccurredAt: contract.Timestamp{Time: time.Now().UTC().Truncate(time.Millisecond)}, Payload: body}
	if _, err = audit.Decode(e); err != nil {
		return err
	}
	w, err := outbox.Bind(tx, s.Timeout)
	if err != nil {
		return err
	}
	return w.Append(ctx, outbox.Record{RoutingKey: "audit.operation.recorded.v1", Envelope: e})
}
