-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE point_freeze (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  freeze_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) NOT NULL,
  points BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'FROZEN',
  idempotency_key VARCHAR(128) NOT NULL,
  consumed_at DATETIME(3) NULL,
  released_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_freeze_no (freeze_no),
  UNIQUE KEY uk_freeze_biz (biz_type, biz_no),
  UNIQUE KEY uk_freeze_idempotency (idempotency_key),
  KEY idx_freeze_user_status (user_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE point_freeze;
