-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE seckill_session
 ADD COLUMN rebuild_until DATETIME(3) NULL,
 ADD COLUMN close_epoch BIGINT UNSIGNED NULL,
 ADD COLUMN drained_at DATETIME(3) NULL,
 ADD COLUMN settled_at DATETIME(3) NULL,
 ADD KEY idx_session_maintenance(settled_at,id);
ALTER TABLE seckill_request ADD COLUMN return_pending TINYINT UNSIGNED NOT NULL DEFAULT 0, ADD KEY idx_transport(session_id,epoch,status);
-- +goose Down
ALTER TABLE seckill_request DROP KEY idx_transport,DROP COLUMN return_pending;
ALTER TABLE seckill_session DROP KEY idx_session_maintenance,DROP COLUMN settled_at,DROP COLUMN drained_at,DROP COLUMN close_epoch,DROP COLUMN rebuild_until;
