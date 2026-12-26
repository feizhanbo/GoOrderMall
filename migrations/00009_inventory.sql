-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE inventory_stock (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  total_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  available_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  reserved_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  seckill_locked_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  sold_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_sku_warehouse (sku_id, warehouse_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_reservation (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  reservation_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  request_digest BINARY(32) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'RESERVED',
  expire_at DATETIME(3) NULL,
  confirmed_at DATETIME(3) NULL,
  released_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_reservation_no (reservation_no),
  UNIQUE KEY uk_reservation_biz (biz_type, biz_no),
  KEY idx_reservation_status_expire (status, expire_at),
  KEY idx_reservation_user (user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_reservation_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  reservation_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  quantity INT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  seckill_session_id BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_reservation_sku (reservation_id, sku_id, warehouse_code),
  KEY idx_sku_warehouse (sku_id, warehouse_code),
  CONSTRAINT fk_reservation_item FOREIGN KEY (reservation_id) REFERENCES inventory_reservation(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  ledger_no VARCHAR(64) NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  operation_type VARCHAR(32) NOT NULL,
  quantity_delta BIGINT NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  reserved_before BIGINT UNSIGNED NOT NULL,
  reserved_after BIGINT UNSIGNED NOT NULL,
  total_before BIGINT UNSIGNED NOT NULL,
  total_after BIGINT UNSIGNED NOT NULL,
  sold_before BIGINT UNSIGNED NOT NULL,
  sold_after BIGINT UNSIGNED NOT NULL,
  locked_before BIGINT UNSIGNED NOT NULL,
  locked_after BIGINT UNSIGNED NOT NULL,
  UNIQUE KEY uk_stock_step (biz_type,biz_no,operation_type,warehouse_code,sku_id),
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_ledger_no (ledger_no),
  KEY idx_sku_created (sku_id, warehouse_code, created_at),
  KEY idx_biz (biz_type, biz_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_adjustment (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  adjustment_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  request_digest BINARY(32) NOT NULL,
  operator_id BIGINT UNSIGNED NOT NULL,
  reason VARCHAR(500) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (adjustment_no),
  UNIQUE KEY uk_adjustment_id (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_adjustment_item (
  adjustment_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  delta BIGINT NOT NULL,
  PRIMARY KEY (adjustment_no,warehouse_code,sku_id),
  FOREIGN KEY (adjustment_no) REFERENCES inventory_adjustment(adjustment_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_stock_bi
BEFORE INSERT ON inventory_stock
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_stock AS DECIMAL(65,0)) = CAST(NEW.available_stock AS DECIMAL(65,0)) + CAST(NEW.reserved_stock AS DECIMAL(65,0)) + CAST(NEW.seckill_locked_stock AS DECIMAL(65,0)) + CAST(NEW.sold_stock AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_inventory_balance';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_stock_bu
BEFORE UPDATE ON inventory_stock
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_stock AS DECIMAL(65,0)) = CAST(NEW.available_stock AS DECIMAL(65,0)) + CAST(NEW.reserved_stock AS DECIMAL(65,0)) + CAST(NEW.seckill_locked_stock AS DECIMAL(65,0)) + CAST(NEW.sold_stock AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_inventory_balance';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_reservation_item_bi
BEFORE INSERT ON inventory_reservation_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_reservation_quantity';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_reservation_item_bu
BEFORE UPDATE ON inventory_reservation_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_reservation_quantity';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_adjustment_item_bi
BEFORE INSERT ON inventory_adjustment_item
FOR EACH ROW
BEGIN
  IF NEW.delta = 0 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_adjustment_nonzero';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_inventory_adjustment_item_bu
BEFORE UPDATE ON inventory_adjustment_item
FOR EACH ROW
BEGIN
  IF NEW.delta = 0 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_adjustment_nonzero';
  END IF;
END;
-- +goose StatementEnd

INSERT INTO admin_role VALUES ('INVENTORY_OPERATOR');
INSERT INTO admin_permission VALUES ('inventory.read'),('inventory.adjust');
INSERT INTO admin_role_permission VALUES
 ('SUPER_ADMIN','inventory.read'),('SUPER_ADMIN','inventory.adjust'),
 ('INVENTORY_OPERATOR','inventory.read'),('INVENTORY_OPERATOR','inventory.adjust'),
 ('AUDITOR','inventory.read'),('PRODUCT_OPERATOR','inventory.read');

-- +goose Down
DELETE FROM admin_role_permission WHERE permission_code IN ('inventory.read','inventory.adjust');
DELETE FROM admin_permission WHERE permission_code IN ('inventory.read','inventory.adjust');
DELETE FROM admin_role WHERE role_code='INVENTORY_OPERATOR';
DROP TABLE inventory_adjustment_item;
DROP TABLE inventory_adjustment;
DROP TABLE inventory_ledger;
DROP TABLE inventory_reservation_item;
DROP TABLE inventory_reservation;
DROP TABLE inventory_stock;
