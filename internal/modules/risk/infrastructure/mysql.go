package infrastructure

import (
	"context"
	"database/sql"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/risk/application"
	"ordersys/internal/modules/risk/domain"
)

type Store struct{ DB *sql.DB }

func (s Store) Rules(ctx context.Context) ([]domain.Rule, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT rule_code,dimension,action,status,window_seconds,max_requests,config FROM risk_rule ORDER BY id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var rules []domain.Rule
	for rows.Next() {
		var r domain.Rule
		if e = rows.Scan(&r.Code, &r.Dimension, &r.Action, &r.Status, &r.Window, &r.Maximum, &r.Config); e != nil {
			return nil, e
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}
func (s Store) Blocked(ctx context.Context, in api.Input) (bool, error) {
	var yes bool
	e := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM risk_blacklist WHERE status='ACTIVE' AND starts_at<=UTC_TIMESTAMP(3) AND (expires_at IS NULL OR expires_at>UTC_TIMESTAMP(3)) AND ((subject_type='IP' AND subject_value=?) OR (subject_type='USER' AND ?<>0 AND subject_value=CAST(? AS CHAR)) OR (subject_type='DEVICE' AND ?<>'' AND subject_value=?)))`, in.IP, in.UserID, in.UserID, in.DeviceID, in.DeviceID).Scan(&yes)
	return yes, e
}
func (s Store) Log(ctx context.Context, r application.Rejection) error {
	var user interface{}
	if r.Input.UserID != 0 {
		user = r.Input.UserID
	}
	_, e := s.DB.ExecContext(ctx, `INSERT INTO risk_access_log(user_id,ip_hash,account_hash,device_hash,realm,scene,rule_code,decision,reason,request_id,trace_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, user, r.Hashes.IP, r.Hashes.Account, r.Hashes.Device, r.Input.Realm, r.Input.Scene, r.Rule, r.Code, "POLICY_DENIED", r.Input.RequestID, r.Input.TraceID)
	return e
}
