-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE fnd_probe (id BIGINT UNSIGNED PRIMARY KEY, quantity BIGINT UNSIGNED NOT NULL, occurred_at DATETIME(3) NOT NULL) ENGINE=InnoDB;
-- +goose StatementBegin
CREATE TRIGGER fnd_probe_bi BEFORE INSERT ON fnd_probe FOR EACH ROW BEGIN
 IF NEW.quantity = 0 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='probe_quantity'; END IF;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fnd_probe_bu BEFORE UPDATE ON fnd_probe FOR EACH ROW BEGIN
 IF NEW.quantity = 0 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='probe_quantity'; END IF;
END;
-- +goose StatementEnd
-- +goose Down
DROP TRIGGER IF EXISTS fnd_probe_bu;
DROP TRIGGER IF EXISTS fnd_probe_bi;
DROP TABLE fnd_probe;
