-- +goose Up
CREATE TABLE payment_gate (
 order_no VARCHAR(64) PRIMARY KEY,
 closing BOOLEAN NOT NULL DEFAULT FALSE,
 active_payment_no VARCHAR(64) NULL,
 winner_trade_id BIGINT UNSIGNED NULL,
 version BIGINT UNSIGNED NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_key (
 user_id BIGINT UNSIGNED NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 idempotency_key VARBINARY(512) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(user_id,order_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_trade (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 channel_code VARCHAR(32) NOT NULL,
 merchant_no VARCHAR(64) NOT NULL,
 environment VARCHAR(16) NOT NULL,
 channel_trade_no VARCHAR(128) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 amount BIGINT UNSIGNED NOT NULL,
 currency_code CHAR(3) NOT NULL,
 paid_at DATETIME(3) NOT NULL,
 confirmed_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_trade(channel_code,merchant_no,environment,channel_trade_no),
 KEY idx_trade_payment(payment_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_mock_channel (
 request_no VARCHAR(128) PRIMARY KEY,
 payment_no VARCHAR(64) NOT NULL UNIQUE,
 order_no VARCHAR(64) NOT NULL,
 amount BIGINT UNSIGNED NOT NULL,
 environment VARCHAR(16) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 status VARCHAR(16) NOT NULL,
 occurred_at DATETIME(3) NOT NULL,
 scenario VARCHAR(32) NULL,
 due_at DATETIME(3) NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_mock_operation (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 operation_no VARCHAR(64) NOT NULL UNIQUE,
 operator_id BIGINT UNSIGNED NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 idempotency_key VARBINARY(512) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 scenario VARCHAR(32) NOT NULL,
 delay_ms INT UNSIGNED NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_control(operator_id,payment_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_order (
  manual_at DATETIME(3) NULL,
  check_token VARCHAR(64) NULL,
  check_until DATETIME(3) NULL,
  KEY idx_due(next_check_at,check_until),
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  payment_no VARCHAR(64) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  unknown_since DATETIME(3) NULL,
  next_check_at DATETIME(3) NULL,
  order_id BIGINT UNSIGNED NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  amount BIGINT UNSIGNED NOT NULL,
  paid_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  channel_code VARCHAR(32) NOT NULL,
  channel_trade_no VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'INIT',
  idempotency_key VARBINARY(512) NOT NULL,
  expire_at DATETIME(3) NULL,
  paid_at DATETIME(3) NULL,
  closed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_payment_no (payment_no),
  UNIQUE KEY uk_payment_idempotency (user_id,order_no,idempotency_key),
  KEY idx_order_status (order_id, status),
  KEY idx_channel_trade (channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE payment_attempt (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  payment_id BIGINT UNSIGNED NOT NULL,
  attempt_no VARCHAR(64) NOT NULL,
  channel_code VARCHAR(32) NOT NULL,
  channel_request_no VARCHAR(128) NOT NULL,
  request_data JSON NULL,
  response_data JSON NULL,
  status VARCHAR(32) NOT NULL,
  error_message VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_attempt_no (attempt_no),
  UNIQUE KEY uk_channel_request (channel_code, channel_request_no),
  KEY idx_payment_created (payment_id, created_at),
  CONSTRAINT fk_payment_attempt FOREIGN KEY (payment_id) REFERENCES payment_order(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
-- +goose Down
DROP TABLE payment_attempt;
DROP TABLE payment_order;
DROP TABLE payment_mock_operation;
DROP TABLE payment_mock_channel;
DROP TABLE payment_trade;
DROP TABLE payment_key;
DROP TABLE payment_gate;
