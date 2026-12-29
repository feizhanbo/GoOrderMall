package recovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
)

type Issue struct {
	ID       uint64             `json:"issue_id,string"`
	Rule     string             `json:"rule"`
	Biz      string             `json:"biz_no"`
	Owner    string             `json:"owner"`
	Advice   string             `json:"advice"`
	Status   string             `json:"status"`
	Evidence json.RawMessage    `json:"evidence"`
	Detected contract.Timestamp `json:"detected_at"`
	Checked  contract.Timestamp `json:"checked_at"`
}
type History struct {
	Status   string             `json:"status"`
	Actor    uint64             `json:"admin_id,string,omitempty"`
	Reason   string             `json:"reason,omitempty"`
	Evidence json.RawMessage    `json:"evidence"`
	At       contract.Timestamp `json:"created_at"`
}

const visible = " FROM inspection_issue WHERE status IN ('OPEN','RECHECK','RESOLVED')"
const issueFields = "SELECT id,rule_code,biz_no,owner_module,advice,status,evidence,detected_at,checked_at"

func readIssue(r interface{ Scan(...any) error }) (Issue, error) {
	var v Issue
	e := r.Scan(&v.ID, &v.Rule, &v.Biz, &v.Owner, &v.Advice, &v.Status, &v.Evidence, &v.Detected.Time, &v.Checked.Time)
	return v, e
}
func (s Store) issues(ctx context.Context, id, p, size, offset uint64) (any, error) {
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if id == 0 {
		page := contract.Page[Issue]{Page: p, PageSize: size, Items: []Issue{}}
		if e = tx.QueryRowContext(ctx, "SELECT COUNT(*)"+visible).Scan(&page.Total); e != nil {
			return nil, e
		}
		rows, e := tx.QueryContext(ctx, issueFields+visible+" ORDER BY detected_at DESC,id DESC LIMIT ? OFFSET ?", size, offset)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		for rows.Next() {
			v, e := readIssue(rows)
			if e != nil {
				return nil, e
			}
			page.Items = append(page.Items, v)
		}
		return page, rows.Err()
	}
	v, e := readIssue(tx.QueryRowContext(ctx, issueFields+visible+" AND id=?", id))
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT status,COALESCE(admin_id,0),COALESCE(reason,''),evidence,created_at FROM inspection_history WHERE issue_id=? ORDER BY id", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var history []History
	for rows.Next() {
		var h History
		if e = rows.Scan(&h.Status, &h.Actor, &h.Reason, &h.Evidence, &h.At.Time); e != nil {
			return nil, e
		}
		history = append(history, h)
	}
	return gin.H{"issue": v, "history": history}, rows.Err()
}

// Serialize with page commits in cursor -> issue order. Invalidate any scan
// started before the operator recorded their action.
func (s Store) review(ctx context.Context, id uint64, a Actor) (bool, error) {
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	var stream string
	if e = tx.QueryRowContext(ctx, "SELECT stream FROM inspection_issue WHERE id=?", id).Scan(&stream); e != nil {
		return false, e
	}
	if e = changed(tx.ExecContext(ctx, "UPDATE inspection_cursor SET version=version+1 WHERE stream=?", stream)); e != nil {
		return false, e
	}
	var old uint64
	var prior string
	e = tx.QueryRowContext(ctx, "SELECT issue_id,reason FROM inspection_history WHERE admin_id=? AND request_key=?", a.ID, a.Key).Scan(&old, &prior)
	if e == nil {
		if old != id || prior != a.Reason {
			return false, ErrConflict
		}
		return false, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	v, e := readIssue(tx.QueryRowContext(ctx, issueFields+visible+" AND id=? FOR UPDATE", id))
	if e != nil {
		return false, e
	}
	if v.Status != "OPEN" {
		return false, ErrBlocked
	}
	res, e := tx.ExecContext(ctx, "INSERT INTO inspection_history(issue_id,status,evidence,admin_id,reason,request_key,created_at) VALUES(?,'RECHECK',?,?,?,?,UTC_TIMESTAMP(3))", id, []byte(v.Evidence), a.ID, a.Reason, a.Key)
	var conflict *mysql.MySQLError
	if errors.As(e, &conflict) && conflict.Number == 1062 {
		return false, ErrConflict
	}
	if e = changed(res, e); e != nil {
		return false, e
	}
	op, e := res.LastInsertId()
	if e != nil {
		return false, e
	}
	if e = changed(tx.ExecContext(ctx, "UPDATE inspection_issue SET status='RECHECK' WHERE id=? AND status='OPEN'", id)); e != nil {
		return false, e
	}
	if e = s.auditAction(ctx, tx, a, op, "inspection.recheck", "InspectionReview", map[string]string{"issue_id": strconv.FormatUint(id, 10)}); e != nil {
		return false, e
	}
	return true, tx.Commit()
}

func (s Store) inspectionHTTP(c *gin.Context, actor admin.Identity, fail func(error)) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), s.Timeout)
	defer cancel()
	no := c.Param("issue_id")
	var id, p, size, off uint64
	var err error
	if no != "" {
		id, err = strconv.ParseUint(no, 10, 64)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != no || c.Request.URL.RawQuery != "" {
			fail(admin.Fail("VALIDATION_ERROR"))
			return
		}
	} else {
		var src string
		p, size, off, src, err = filter(c.Request.URL.RawQuery)
		if err != nil || src != "" {
			fail(admin.Fail("VALIDATION_ERROR"))
			return
		}
	}
	status := 200
	var data any
	req := c.GetString("request_id")
	if c.Request.Method == "POST" {
		keys := c.Request.Header.Values("Idempotency-Key")
		text, ok := reason(c)
		if !ok || len(keys) != 1 || !uuid.MatchString(keys[0]) {
			fail(admin.Fail("VALIDATION_ERROR"))
			return
		}
		var fresh bool
		fresh, err = s.review(ctx, id, Actor{actor.AdminID, keys[0], text, req, c.GetString("trace_id")})
		if fresh {
			status = 202
		}
		data = gin.H{"issue_id": no, "accepted": true}
	} else {
		data, err = s.issues(ctx, id, p, size, off)
	}
	if err != nil {
		fail(err)
		return
	}
	c.JSON(status, contract.OK(data, req, time.Now().UTC()))
}
