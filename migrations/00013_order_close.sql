-- +goose Up
ALTER TABLE payment_trade ADD INDEX idx_trade_order(order_no,id);
CREATE TABLE order_cancel_key (
 user_id BIGINT UNSIGNED NOT NULL,
 idempotency_key VARBINARY(128) NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(user_id,order_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_payment_exception (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_no VARCHAR(64) NOT NULL,
  payment_no VARCHAR(64) NOT NULL,
  exception_type VARCHAR(32) NOT NULL,
  channel_trade_no VARCHAR(128) NOT NULL,
  amount BIGINT UNSIGNED NULL,
  detail JSON NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'OPEN',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_payment_anomaly (order_no,payment_no,channel_trade_no,exception_type),
  KEY idx_order_status (order_no, status),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_refund (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  refund_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  refund_kind VARCHAR(32) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  source_trade_id BIGINT UNSIGNED NOT NULL,
  accepted_at DATETIME(3) NULL,
  unknown_since DATETIME(3) NULL,
  next_check_at DATETIME(3) NULL,
  auto_retries INT UNSIGNED NOT NULL DEFAULT 0,
  payment_id BIGINT UNSIGNED NOT NULL,
  order_id BIGINT UNSIGNED NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  refund_amount BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  reason VARCHAR(512) NULL,
  channel_refund_no VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  idempotency_key VARBINARY(512) NOT NULL,
  succeeded_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_refund_no (refund_no),
  UNIQUE KEY uk_refund_idempotency (user_id,refund_kind,idempotency_key),
  KEY idx_refund_trade (source_trade_id, status),
  KEY idx_refund_payment (payment_id, status),
  KEY idx_refund_order (order_id, created_at),
  CONSTRAINT fk_refund_payment FOREIGN KEY (payment_id) REFERENCES payment_order(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
INSERT INTO order_payment_exception(order_no,payment_no,channel_trade_no,exception_type,created_at)
 SELECT order_no,payment_no,channel_trade_no,reason,created_at FROM order_payment_review;

-- +goose Down
ALTER TABLE payment_trade DROP INDEX idx_trade_order;
DROP TABLE payment_refund;
DROP TABLE order_payment_exception;
DROP TABLE order_cancel_key;
