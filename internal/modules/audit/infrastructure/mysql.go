package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

type Store struct {
	DB      *sql.DB
	Timeout time.Duration
}

func (s Store) Consume(ctx context.Context, e event.Envelope, p api.Payload) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	box, err := inbox.Bind(tx, s.Timeout)
	if err != nil {
		return err
	}
	_, err = box.Process(ctx, "audit.operation.v1", e, func(ctx context.Context) error {
		var actor interface{}
		if p.OperatorID != nil {
			actor = string(*p.OperatorID)
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO audit_operation_log(event_id,operator_type,operator_id,module,action,target_type,target_id,reason,request_id,before_data,after_data,trace_id,occurred_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.EventID, p.OperatorType, actor, p.Module, p.Action, p.TargetType, string(p.TargetID), p.Reason, p.RequestID, []byte(p.Before), []byte(p.After), e.TraceID, e.OccurredAt.Time)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("audit insert affected rows")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s Store) List(ctx context.Context, q api.Query) (api.Page, error) {
	out := api.Page{Items: []api.Log{}, Page: q.Page, PageSize: q.PageSize}
	where := " WHERE 1=1"
	args := []interface{}{}
	for _, v := range []struct{ column, value string }{{"operator_id", q.OperatorID}, {"target_id", q.TargetID}, {"module", q.Module}} {
		if v.value != "" {
			where += " AND " + v.column + "=?"
			args = append(args, v.value)
		}
	}
	if q.From != nil {
		where += " AND occurred_at>=?"
		args = append(args, *q.From)
	}
	if q.To != nil {
		where += " AND occurred_at<?"
		args = append(args, *q.To)
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_operation_log"+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	args = append(args, q.PageSize, (q.Page-1)*q.PageSize)
	rows, err := tx.QueryContext(ctx, `SELECT event_id,operator_type,operator_id,module,action,target_type,target_id,reason,request_id,before_data,after_data,trace_id,occurred_at FROM audit_operation_log`+where+" ORDER BY occurred_at DESC,id DESC LIMIT ? OFFSET ?", args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l api.Log
		var actor, trace sql.NullString
		var before, after []byte
		if err = rows.Scan(&l.EventID, &l.OperatorType, &actor, &l.Module, &l.Action, &l.TargetType, &l.TargetID, &l.Reason, &l.RequestID, &before, &after, &trace, &l.OccurredAt.Time); err != nil {
			return out, err
		}
		if actor.Valid {
			id := contract.ID(actor.String)
			l.OperatorID = &id
		}
		l.TraceID = trace.String
		l.Before = json.RawMessage(before)
		l.After = json.RawMessage(after)
		if len(l.Before) == 0 {
			l.Before = json.RawMessage("null")
		}
		if len(l.After) == 0 {
			l.After = json.RawMessage("null")
		}
		out.Items = append(out.Items, l)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
