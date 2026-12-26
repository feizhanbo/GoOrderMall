-- +goose Up
ALTER TABLE cart_item ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1;
CREATE TABLE order_quote (
 quote_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
 user_id BIGINT UNSIGNED NOT NULL,
 address_id BIGINT UNSIGNED NOT NULL,
 source VARCHAR(16) NOT NULL,
 items_snapshot JSON NOT NULL,
 goods_amount BIGINT UNSIGNED NOT NULL,
 freight_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
 currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
 issued_at DATETIME(3) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 KEY idx_user_expire(user_id,expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE order_main (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  order_type VARCHAR(32) NOT NULL,
  quote_id VARCHAR(64) NULL,
  request_digest BINARY(32) NOT NULL,
  remark VARCHAR(500) NULL,
  create_failure_code VARCHAR(64) NULL,
  close_reason VARCHAR(32) NULL,
  release_phase VARCHAR(16) NOT NULL DEFAULT 'NONE',
  winning_payment_no VARCHAR(64) NULL,
  refund_deadline DATETIME(3) NULL,
  freight_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  refunded_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  refunding_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  UNIQUE KEY uk_order_quote (quote_id),
  status VARCHAR(32) NOT NULL,
  idempotency_key VARBINARY(512) NOT NULL,
  address_snapshot JSON NOT NULL,
  goods_amount BIGINT UNSIGNED NOT NULL,
  discount_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_used BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_deduct_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  payable_amount BIGINT UNSIGNED NOT NULL,
  paid_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  reservation_no VARCHAR(64) NULL,
  point_freeze_no VARCHAR(64) NULL,
  payment_deadline DATETIME(3) NULL,
  paid_at DATETIME(3) NULL,
  closed_at DATETIME(3) NULL,
  version INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_order_no (order_no),
  UNIQUE KEY uk_user_idempotency (user_id, idempotency_key),
  KEY idx_user_status_created (user_id, status, created_at),
  KEY idx_status_deadline (status, payment_deadline),
  KEY idx_reservation_no (reservation_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE order_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_id BIGINT UNSIGNED NOT NULL,
  spu_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  spu_no VARCHAR(64) NOT NULL,
  sku_no VARCHAR(64) NOT NULL,
  product_name_snapshot VARCHAR(255) NOT NULL,
  sku_name_snapshot VARCHAR(255) NOT NULL,
  image_snapshot VARCHAR(512) NULL,
  unit_price BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  refunded_qty INT UNSIGNED NOT NULL DEFAULT 0,
  refunding_qty INT UNSIGNED NOT NULL DEFAULT 0,
  source_item_id BIGINT UNSIGNED NULL,
  source_version BIGINT UNSIGNED NULL,
  goods_amount BIGINT UNSIGNED NOT NULL,
  discount_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_deduct_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  payable_amount BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_order_sku (order_id, sku_id),
  KEY idx_sku (sku_id),
  CONSTRAINT fk_order_item_main FOREIGN KEY (order_id) REFERENCES order_main(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE order_status_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_id BIGINT UNSIGNED NOT NULL,
  from_status VARCHAR(32) NULL,
  to_status VARCHAR(32) NOT NULL,
  reason VARCHAR(512) NULL,
  operator_type VARCHAR(32) NOT NULL,
  operator_id BIGINT UNSIGNED NULL,
  trace_id VARCHAR(64) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_order_created (order_id, created_at),
  CONSTRAINT fk_order_status_main FOREIGN KEY (order_id) REFERENCES order_main(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
-- +goose StatementBegin
CREATE TRIGGER trg_order_item_bi
BEFORE INSERT ON order_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_order_item_quantity';
  END IF;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER trg_order_item_bu
BEFORE UPDATE ON order_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_order_item_quantity';
  END IF;
END;
-- +goose StatementEnd
-- +goose Down
DROP TABLE order_status_log;
DROP TABLE order_item;
DROP TABLE order_main;
DROP TABLE order_quote;
ALTER TABLE cart_item DROP COLUMN version;
