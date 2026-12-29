-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE task_retry_authorization (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  task_no VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  admin_id BIGINT UNSIGNED NOT NULL,
  idempotency_key BINARY(36) NOT NULL,
  request_hash BINARY(32) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_retry_target (task_no),
  UNIQUE KEY uk_retry_request (admin_id,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
-- +goose Down
DROP TABLE task_retry_authorization;
