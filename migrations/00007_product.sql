-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE product_tree_lock (id TINYINT UNSIGNED PRIMARY KEY) ENGINE=InnoDB;
INSERT INTO product_tree_lock VALUES (1);

CREATE TABLE product_category (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  parent_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  category_code VARCHAR(64) NOT NULL,
  category_name VARCHAR(128) NOT NULL,
  level TINYINT UNSIGNED NOT NULL,
  sort_order INT NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_category_code (category_code),
  KEY idx_parent_status (parent_id, status, sort_order)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_spu (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  spu_no VARCHAR(64) NOT NULL,
  cache_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  category_id BIGINT UNSIGNED NOT NULL,
  product_name VARCHAR(255) NOT NULL,
  subtitle VARCHAR(512) NULL,
  description TEXT NULL,
  main_image VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_spu_no (spu_no),
  KEY idx_category_status (category_id, status),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_sku (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  sku_no VARCHAR(64) NOT NULL,
  spu_id BIGINT UNSIGNED NOT NULL,
  sku_code VARCHAR(64) NOT NULL,
  sku_name VARCHAR(255) NOT NULL,
  attributes JSON NULL,
  sale_price BIGINT UNSIGNED NOT NULL,
  market_price BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  weight_gram INT UNSIGNED NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_sku_no (sku_no),
  UNIQUE KEY uk_sku_code (sku_code),
  KEY idx_spu_status (spu_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_spu_image (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  spu_id BIGINT UNSIGNED NOT NULL,
  position TINYINT UNSIGNED NOT NULL,
  url VARCHAR(512) NOT NULL,
  UNIQUE KEY uk_image_position (spu_id, position),
  FOREIGN KEY (spu_id) REFERENCES product_spu(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose StatementBegin
CREATE TRIGGER product_sku_insert BEFORE INSERT ON product_sku FOR EACH ROW
BEGIN
  IF NEW.sale_price < 1 OR NEW.market_price < 0 OR BINARY NEW.currency_code <> BINARY 'CNY' THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid product sku';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER product_sku_update BEFORE UPDATE ON product_sku FOR EACH ROW
BEGIN
  IF NEW.sale_price < 1 OR NEW.market_price < 0 OR BINARY NEW.currency_code <> BINARY 'CNY' THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid product sku';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER product_spu_image_insert BEFORE INSERT ON product_spu_image FOR EACH ROW
BEGIN
  IF NEW.position NOT BETWEEN 1 AND 9 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid product spu_image';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER product_spu_image_update BEFORE UPDATE ON product_spu_image FOR EACH ROW
BEGIN
  IF NEW.position NOT BETWEEN 1 AND 9 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'invalid product spu_image';
  END IF;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE product_spu_image;
DROP TABLE product_sku;
DROP TABLE product_spu;
DROP TABLE product_category;
DROP TABLE product_tree_lock;
