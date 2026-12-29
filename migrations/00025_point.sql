-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE point_account (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  available_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  frozen_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  total_earned_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  total_spent_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_point_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE point_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  ledger_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  change_type VARCHAR(32) NOT NULL,
  points BIGINT UNSIGNED NOT NULL,
  delta_available BIGINT NOT NULL,
  delta_frozen BIGINT NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  frozen_before BIGINT UNSIGNED NOT NULL,
  frozen_after BIGINT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  source_no VARCHAR(64) NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  remark VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_point_ledger_no (ledger_no),
  UNIQUE KEY uk_point_idempotency (idempotency_key),
  KEY idx_point_user_created (user_id, created_at),
  KEY idx_point_page (user_id,id), UNIQUE KEY uk_point_source (source_type,source_no,change_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
INSERT INTO inspection_cursor(stream) VALUES ('point');
-- +goose Down
DELETE FROM inspection_cursor WHERE stream='point';
DROP TABLE point_ledger;
DROP TABLE point_account;
