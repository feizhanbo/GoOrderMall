-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE inventory_seckill_quota (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  total_quota BIGINT UNSIGNED NOT NULL,
  available_quota BIGINT UNSIGNED NOT NULL,
  reserved_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  sold_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  released_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'OPEN',
  close_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_sku (session_id, sku_id, warehouse_code),
  KEY idx_quota_status (status, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_user_quota (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  limit_qty INT UNSIGNED NOT NULL,
  reserved_qty INT UNSIGNED NOT NULL DEFAULT 0,
  purchased_qty INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_session_sku (session_id, sku_id, user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

ALTER TABLE inventory_reservation
  ADD COLUMN seckill_request_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  ADD UNIQUE KEY uk_seckill_request(seckill_request_no);

CREATE TABLE inventory_seckill_ledger (
  ledger_no CHAR(36) NOT NULL PRIMARY KEY,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  operation_type VARCHAR(24) NOT NULL,
  operation_key VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  reservation_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  quantity BIGINT UNSIGNED NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  reserved_before BIGINT UNSIGNED NOT NULL,
  sold_before BIGINT UNSIGNED NOT NULL,
  released_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  reserved_after BIGINT UNSIGNED NOT NULL,
  sold_after BIGINT UNSIGNED NOT NULL,
  released_after BIGINT UNSIGNED NOT NULL,
  version BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_quota_step(session_id,sku_id,warehouse_code,operation_type,operation_key),
  UNIQUE KEY uk_quota_version(session_id,sku_id,warehouse_code,version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE seckill_limit_operation (
  request_no VARCHAR(64) COLLATE utf8mb4_bin PRIMARY KEY,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  request_digest BINARY(32) NOT NULL,
  order_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  status VARCHAR(16) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_limit_order(order_no),
  KEY idx_limit_user(session_id,sku_id,user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_seckill_quota_bi BEFORE INSERT ON inventory_seckill_quota
FOR EACH ROW
BEGIN
  IF NOT (NEW.total_quota > 0 AND CAST(NEW.total_quota AS DECIMAL(65,0)) = CAST(NEW.available_quota AS DECIMAL(65,0)) + NEW.reserved_quota + NEW.sold_quota + NEW.released_quota) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid_inventory_seckill_quota';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_seckill_quota_bu BEFORE UPDATE ON inventory_seckill_quota
FOR EACH ROW
BEGIN
  IF NOT (NEW.total_quota > 0 AND CAST(NEW.total_quota AS DECIMAL(65,0)) = CAST(NEW.available_quota AS DECIMAL(65,0)) + NEW.reserved_quota + NEW.sold_quota + NEW.released_quota) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid_inventory_seckill_quota';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_seckill_user_quota_bi BEFORE INSERT ON seckill_user_quota
FOR EACH ROW
BEGIN
  IF NOT (NEW.limit_qty > 0 AND CAST(NEW.reserved_qty AS DECIMAL(65,0)) + NEW.purchased_qty <= NEW.limit_qty) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid_seckill_user_quota';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_seckill_user_quota_bu BEFORE UPDATE ON seckill_user_quota
FOR EACH ROW
BEGIN
  IF NOT (NEW.limit_qty > 0 AND CAST(NEW.reserved_qty AS DECIMAL(65,0)) + NEW.purchased_qty <= NEW.limit_qty) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid_seckill_user_quota';
  END IF;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE seckill_limit_operation;
DROP TABLE seckill_user_quota;
DROP TABLE inventory_seckill_ledger;
ALTER TABLE inventory_reservation DROP INDEX uk_seckill_request, DROP COLUMN seckill_request_no;
DROP TABLE inventory_seckill_quota;
