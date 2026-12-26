-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE fnd_probe ADD COLUMN note VARCHAR(64) NULL;
-- +goose Down
ALTER TABLE fnd_probe DROP COLUMN note;
