-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE seckill_request (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  request_no VARCHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  request_key VARBINARY(128) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  snapshot_digest BINARY(32) NOT NULL,
  session_version BIGINT UNSIGNED NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  address_id BIGINT UNSIGNED NOT NULL,
  address_snapshot JSON NOT NULL,
  sku_snapshot JSON NOT NULL,
  unit_price BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL,
  trace_id VARCHAR(64) NOT NULL,
  event_id CHAR(36) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  locked_until DATETIME(3) NULL,
  order_no VARCHAR(64) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PREPARED',
  failure_code VARCHAR(64) NULL,
  accepted_at DATETIME(3) NULL,
  processed_at DATETIME(3) NULL,
  compensated_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_request_no (request_no),
  UNIQUE KEY uk_request_order (order_no),
  UNIQUE KEY uk_request_event (event_id),
  KEY idx_request_recovery (status, locked_until),
  UNIQUE KEY uk_user_request (user_id, session_id, request_key),
  KEY idx_session_status (session_id, status, accepted_at),
  KEY idx_user_session (user_id, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE seckill_request;
