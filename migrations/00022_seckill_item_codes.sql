-- +goose NO TRANSACTION
-- +goose Up
-- +goose StatementBegin
CREATE TRIGGER trg_order_item_codes_bi BEFORE INSERT ON order_item FOR EACH ROW
BEGIN
 IF (NEW.spu_no IS NULL OR NEW.sku_no IS NULL) AND NOT EXISTS
    (SELECT 1 FROM order_main WHERE id=NEW.order_id AND order_type='SECKILL') THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='missing order item codes';
 END IF;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER trg_order_item_codes_bu BEFORE UPDATE ON order_item FOR EACH ROW
BEGIN
 IF (NEW.spu_no IS NULL OR NEW.sku_no IS NULL) AND NOT EXISTS
    (SELECT 1 FROM order_main WHERE id=NEW.order_id AND order_type='SECKILL') THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='missing order item codes';
 END IF;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER trg_order_type_bu BEFORE UPDATE ON order_main FOR EACH ROW
BEGIN
 IF NOT (NEW.order_type <=> OLD.order_type) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable order type';
 END IF;
END;
-- +goose StatementEnd
ALTER TABLE order_item MODIFY spu_no VARCHAR(64) NULL, MODIFY sku_no VARCHAR(64) NULL;

-- +goose Down
ALTER TABLE order_item MODIFY spu_no VARCHAR(64) NOT NULL, MODIFY sku_no VARCHAR(64) NOT NULL;
DROP TRIGGER trg_order_type_bu;
DROP TRIGGER trg_order_item_codes_bu;
DROP TRIGGER trg_order_item_codes_bi;
