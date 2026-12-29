package recovery

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/inspection"
)

func (s Store) Due(ctx context.Context, stream string) (inspection.Cursor, bool, error) {
	c := inspection.Cursor{Stream: stream}
	var due bool
	e := s.DB.QueryRowContext(ctx, "SELECT after_id,version,next_at<=UTC_TIMESTAMP(3) FROM inspection_cursor WHERE stream=?", stream).Scan(&c.After, &c.Version, &due)
	if e != nil {
		return c, false, e
	}
	var source uint64
	e = s.DB.QueryRowContext(ctx, "SELECT id,source_id,rule_code FROM inspection_issue WHERE stream=? AND status='RECHECK' ORDER BY id LIMIT 1", stream).Scan(&c.Issue, &source, &c.Rule)
	if errors.Is(e, sql.ErrNoRows) {
		return c, due, nil
	}
	if e != nil {
		return c, false, e
	}
	c.After = source - 1
	return c, true, nil
}
func changed(res sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// The cursor CAS fences stale observations, including pages read before an
// operator requested a recheck. Business reads finish before this transaction.
func (s Store) CommitPage(ctx context.Context, c inspection.Cursor, last uint64, page []inspection.Observation) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if c.Issue == 0 {
		e = changed(tx.ExecContext(ctx, `UPDATE inspection_cursor SET after_id=?,version=version+1,next_at=IF(?=0,UTC_TIMESTAMP(3)+INTERVAL 5 MINUTE,UTC_TIMESTAMP(3)) WHERE stream=? AND version=?`, last, last, c.Stream, c.Version))
	} else {
		e = changed(tx.ExecContext(ctx, "UPDATE inspection_cursor SET version=version+1 WHERE stream=? AND version=?", c.Stream, c.Version))
	}
	if e != nil {
		return e
	}
	for _, v := range page {
		if e = observe(ctx, tx, c, v); e != nil {
			return e
		}
	}
	return tx.Commit()
}

func observe(ctx context.Context, tx *sql.Tx, c inspection.Cursor, v inspection.Observation) error {
	var id uint64
	var old string
	e := tx.QueryRowContext(ctx, "SELECT id,status FROM inspection_issue WHERE rule_code=? AND biz_no=? FOR UPDATE", v.Rule, v.Biz).Scan(&id, &old)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if c.Issue != 0 && (id != c.Issue || old != "RECHECK") {
		return ErrConflict
	}
	if old == "RECHECK" && c.Issue == 0 {
		return nil
	}
	state := "OPEN"
	switch {
	case !v.Failed:
		if old == "" || old == "RESOLVED" || old == "CLEAR" {
			return nil
		}
		state = "RESOLVED"
		if old == "WATCH" {
			state = "CLEAR"
		}
	case !v.Immediate && (old == "" || old == "CLEAR" || old == "RESOLVED"):
		state = "WATCH"
	}
	if old == "" {
		res, e := tx.ExecContext(ctx, "INSERT INTO inspection_issue(stream,source_id,rule_code,biz_no,owner_module,advice,evidence,status,detected_at,checked_at) VALUES(?,?,?,?,?,?,?,?,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))", c.Stream, v.Source, v.Rule, v.Biz, v.Owner, v.Advice, []byte(v.Evidence), state)
		if e = changed(res, e); e != nil {
			return e
		}
		n, e := res.LastInsertId()
		if e != nil {
			return e
		}
		id = uint64(n)
	} else {
		res, e := tx.ExecContext(ctx, "UPDATE inspection_issue SET detected_at=IF(status IN ('CLEAR','RESOLVED'),UTC_TIMESTAMP(3),detected_at),checked_at=UTC_TIMESTAMP(3),evidence=?,status=? WHERE id=?", []byte(v.Evidence), state, id)
		if e != nil {
			return e
		}
		if _, e = res.RowsAffected(); e != nil {
			return e
		}
	}
	if state == old {
		return nil
	}
	return changed(tx.ExecContext(ctx, "INSERT INTO inspection_history(issue_id,status,evidence,created_at) VALUES(?,?,?,UTC_TIMESTAMP(3))", id, state, []byte(v.Evidence)))
}
