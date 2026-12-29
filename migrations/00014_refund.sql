-- +goose Up
ALTER TABLE payment_refund ADD active_request VARCHAR(64), ADD manual_at DATETIME(3), ADD failure_code VARCHAR(64), ADD failed_at DATETIME(3), ADD check_token VARCHAR(64), ADD KEY due_refund(status,next_check_at);
CREATE TABLE order_refund (
 refund_no VARCHAR(64) PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, order_no VARCHAR(64) NOT NULL, payment_no VARCHAR(64) NOT NULL,
 refund_kind VARCHAR(16) NOT NULL, refund_type VARCHAR(16) NULL, reason VARCHAR(500), status VARCHAR(32) NOT NULL,
 refund_amount BIGINT UNSIGNED NOT NULL, request_digest BINARY(32), idempotency_key VARBINARY(128),
 failure_code VARCHAR(64), reapply_until DATETIME(3), created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 next_sync DATETIME(3), UNIQUE KEY uk_application(user_id,idempotency_key), KEY due_sync(next_sync), KEY by_order(order_no,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_item (
 refund_no VARCHAR(64) NOT NULL, order_item_id BIGINT UNSIGNED NOT NULL, quantity INT UNSIGNED NOT NULL,
 unit_price BIGINT UNSIGNED NOT NULL, amount BIGINT UNSIGNED NOT NULL, extension_qty INT UNSIGNED NOT NULL DEFAULT 0,
 PRIMARY KEY(refund_no,order_item_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_credit (
 refund_no VARCHAR(64) NOT NULL, source_no VARCHAR(64) NOT NULL, order_item_id BIGINT UNSIGNED NOT NULL, quantity INT UNSIGNED NOT NULL,
 PRIMARY KEY(refund_no,source_no,order_item_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE refund_review (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, refund_no VARCHAR(64) NOT NULL UNIQUE,
 reviewer_id BIGINT UNSIGNED NOT NULL, decision VARCHAR(16) NOT NULL, reason VARCHAR(500) NOT NULL,
 reject_reason_code VARCHAR(64), reject_reason VARCHAR(500), internal_remark VARCHAR(1000),
 reviewed_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), idempotency_key VARBINARY(128) NOT NULL, request_digest BINARY(32) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_receipt (
 event_id VARCHAR(64) PRIMARY KEY, refund_no VARCHAR(64) NOT NULL, payload JSON NOT NULL, status VARCHAR(16) NOT NULL,
 next_check_at DATETIME(3), KEY due_receipt(next_check_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE refund_attempt (
 attempt_no VARCHAR(64) PRIMARY KEY, channel_code VARCHAR(32) NOT NULL, channel_request_no VARCHAR(64) NOT NULL,
 refund_no VARCHAR(64) NOT NULL, attempt_kind VARCHAR(16) NOT NULL, status VARCHAR(32) NOT NULL,
 error_code VARCHAR(64), request_digest BINARY(32) NOT NULL, created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_request(channel_code,channel_request_no), KEY refund_idx(refund_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_refund_operation (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, operation_no VARCHAR(64) NOT NULL UNIQUE, refund_no VARCHAR(64) NOT NULL,
 operator_id BIGINT UNSIGNED NOT NULL, action VARCHAR(32) NOT NULL, reason VARCHAR(500) NOT NULL, idempotency_key VARBINARY(128) NOT NULL,
 request_digest BINARY(32) NOT NULL, result VARCHAR(32) NOT NULL, created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_operation(operator_id,action,refund_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_mock_refund (
 request_no VARCHAR(64) PRIMARY KEY, refund_no VARCHAR(64) NOT NULL, environment VARCHAR(16) NOT NULL,
 status VARCHAR(32) NOT NULL, amount BIGINT UNSIGNED NOT NULL, occurred_at DATETIME(3) NOT NULL,
 due_at DATETIME(3), retryable BOOLEAN NOT NULL DEFAULT TRUE, resolved BOOLEAN NOT NULL DEFAULT TRUE,
 KEY refund_idx(refund_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_refund_delivery (
 operation_no VARCHAR(64) NOT NULL, position_no INT NOT NULL, notice JSON NOT NULL, attempts INT NOT NULL DEFAULT 0,
 status VARCHAR(16) NOT NULL DEFAULT 'PENDING', next_at DATETIME(3) NOT NULL, lease_token VARCHAR(64),
 PRIMARY KEY(operation_no,position_no), KEY due_delivery(status,next_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE payment_refund_delivery;
DROP TABLE payment_mock_refund;
DROP TABLE payment_refund_operation;
DROP TABLE refund_attempt;
DROP TABLE order_refund_receipt;
DROP TABLE refund_review;
DROP TABLE order_refund_credit;
DROP TABLE order_refund_item;
DROP TABLE order_refund;
ALTER TABLE payment_refund DROP INDEX due_refund, DROP active_request, DROP manual_at, DROP failure_code, DROP failed_at, DROP check_token;
