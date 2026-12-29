-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE payment_reconcile_result (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 environment VARCHAR(16) NOT NULL,
 kind VARCHAR(12) NOT NULL,
 request_no VARBINARY(512) NOT NULL,
 biz_no VARCHAR(64) NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 local_status VARCHAR(32) NOT NULL,
 channel_status VARCHAR(32) NOT NULL,
 local_amount BIGINT UNSIGNED NULL,
 channel_amount BIGINT UNSIGNED NULL,
 reason VARCHAR(48) NOT NULL,
 disposition VARCHAR(16) NOT NULL,
 detected_at DATETIME(3),
 checked_at DATETIME(3) NOT NULL,
 UNIQUE KEY uk_check(environment,kind,request_no),
 KEY idx_attention(environment,disposition,checked_at),
 KEY idx_business(environment,kind,biz_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_reconcile_cursor (
 environment VARCHAR(16) NOT NULL,
 kind VARCHAR(12) NOT NULL,
 last_request VARBINARY(512) NOT NULL,
 next_at DATETIME(3) NOT NULL,
 token CHAR(32),
 PRIMARY KEY(environment,kind)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE payment_reconcile_cursor;
DROP TABLE payment_reconcile_result;
