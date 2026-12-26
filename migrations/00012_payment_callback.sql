-- +goose Up
CREATE TABLE payment_mock_delivery (
 operation_no VARCHAR(64) PRIMARY KEY,
 payment_no VARCHAR(64) NOT NULL,
 position_no INT UNSIGNED NOT NULL DEFAULT 0,
 attempts INT UNSIGNED NOT NULL DEFAULT 0,
 status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
 next_at DATETIME(3) NOT NULL,
 lease_token VARCHAR(64) NULL,
 KEY idx_delivery(status,next_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE payment_callback_conflict (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 fingerprint BINARY(32) NOT NULL UNIQUE,
 reason VARCHAR(64) NOT NULL,
 received_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE order_payment_review (
 event_id VARCHAR(64) PRIMARY KEY,
 order_no VARCHAR(64) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 channel_trade_no VARCHAR(128) NOT NULL,
 reason VARCHAR(64) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_review(payment_no,channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_callback_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  channel_code VARCHAR(32) NOT NULL,
  channel_event_id VARCHAR(128) NULL,
  callback_fingerprint BINARY(32) NOT NULL,
  payment_no VARCHAR(64) NULL,
  callback_kind VARCHAR(16) NOT NULL,
  refund_no VARCHAR(64) NULL,
  KEY idx_callback_refund (refund_no),
  channel_trade_no VARCHAR(128) NULL,
  signature_verified TINYINT NOT NULL DEFAULT 0,
  process_status VARCHAR(32) NOT NULL DEFAULT 'RECEIVED',
  payload JSON NOT NULL,
  received_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  processed_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_callback_fingerprint (channel_code, callback_fingerprint),
  UNIQUE KEY uk_channel_event (channel_code, channel_event_id),
  KEY idx_callback_payment (payment_no),
  KEY idx_callback_trade (channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE payment_callback_log;
DROP TABLE order_payment_review;
DROP TABLE payment_callback_conflict;
DROP TABLE payment_mock_delivery;
