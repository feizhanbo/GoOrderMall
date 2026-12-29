-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE seckill_activity (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  publish_task_no VARCHAR(64) NULL,
  published_at DATETIME(3) NULL,
  activity_no VARCHAR(64) NOT NULL,
  activity_name VARCHAR(128) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_activity_no (activity_no),
  KEY idx_activity_status_time (status, start_at, end_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_session (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_no VARCHAR(64) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  epoch BIGINT UNSIGNED NOT NULL DEFAULT 1,
  warmed_at DATETIME(3) NULL,
  admission_enabled TINYINT UNSIGNED NOT NULL DEFAULT 0,
  activity_id BIGINT UNSIGNED NOT NULL,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_no (session_no),
  UNIQUE KEY uk_activity_start (activity_id, start_at),
  KEY idx_session_status_time (status, start_at, end_at),
  CONSTRAINT fk_seckill_session_activity FOREIGN KEY (activity_id) REFERENCES seckill_activity(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_session_sku (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  seckill_price BIGINT UNSIGNED NOT NULL,
  planned_quota BIGINT UNSIGNED NOT NULL,
  per_user_limit INT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_sku (session_id, sku_id),
  CONSTRAINT fk_session_sku FOREIGN KEY (session_id) REFERENCES seckill_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_admin_write (
 admin_id BIGINT UNSIGNED NOT NULL,
 action_code VARCHAR(64) NOT NULL,
 resource_id BIGINT UNSIGNED NOT NULL,
 request_key BINARY(36) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 response JSON NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(admin_id,action_code,resource_id,request_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE inventory_allocation_fence (
 session_id BIGINT UNSIGNED NOT NULL,
 sku_id BIGINT UNSIGNED NOT NULL,
 warehouse_code VARCHAR(64) NOT NULL,
 cancelled TINYINT UNSIGNED NOT NULL DEFAULT 0,
 PRIMARY KEY(session_id,sku_id,warehouse_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
DROP TABLE inventory_allocation_fence;
DROP TABLE seckill_admin_write;
DROP TABLE seckill_session_sku;
DROP TABLE seckill_session;
DROP TABLE seckill_activity;
