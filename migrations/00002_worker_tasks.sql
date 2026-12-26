-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE worker_tasks (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  task_no VARCHAR(64) NOT NULL,
  task_key VARBINARY(512) NOT NULL,
  task_type VARCHAR(64) NOT NULL,
  biz_key VARCHAR(128) NOT NULL,
  payload JSON NOT NULL,
  request_hash BINARY(32) NOT NULL,
  trace_id VARCHAR(64) NULL,
  claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  max_attempts INT UNSIGNED NOT NULL,
  next_run_at DATETIME(3) NOT NULL,
  locked_by VARCHAR(128) NULL,
  locked_until DATETIME(3) NULL,
  last_error VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_task_no (task_no),
  UNIQUE KEY uk_task_key (task_key),
  KEY idx_task_run (status, next_run_at),
  KEY idx_task_lock (status, locked_until)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE worker_tasks;
