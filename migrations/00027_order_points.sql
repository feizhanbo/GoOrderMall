-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE order_quote ADD points_used BIGINT UNSIGNED NOT NULL DEFAULT 0;
ALTER TABLE order_main ADD points_consumed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE order_refund ADD points_returned BIGINT UNSIGNED NOT NULL DEFAULT 0, ADD points_posted BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose Down
ALTER TABLE order_refund DROP points_posted, DROP points_returned;
ALTER TABLE order_main DROP points_consumed;
ALTER TABLE order_quote DROP points_used;
