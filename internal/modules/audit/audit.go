package audit

import (
	"context"
	"database/sql"
	"errors"
	"ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/audit/application"
	"ordersys/internal/modules/audit/infrastructure"
	"time"
)

func New(ctx context.Context, db *sql.DB, timeout time.Duration) (api.Service, error) {
	if db == nil || timeout <= 0 {
		return nil, errors.New("invalid audit dependencies")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT event_id,operator_type,operator_id,module,action,target_type,target_id,reason,request_id,before_data,after_data,trace_id,occurred_at FROM audit_operation_log LIMIT 0")
	if err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	return application.Service{Store: infrastructure.Store{DB: db, Timeout: timeout}, Timeout: timeout}, nil
}
