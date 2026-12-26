-- +goose NO TRANSACTION
-- +goose Up

CREATE TABLE outbox_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  event_id CHAR(36) NOT NULL,
  event_type VARCHAR(128) NOT NULL,
  producer VARCHAR(64) NOT NULL,
  occurred_at DATETIME(3) NOT NULL,
  event_version INT UNSIGNED NOT NULL DEFAULT 1,
  aggregate_type VARCHAR(64) NOT NULL,
  aggregate_id VARCHAR(64) NOT NULL,
  aggregate_version BIGINT UNSIGNED NULL,
  routing_key VARCHAR(128) NOT NULL,
  trace_id VARCHAR(64) NULL,
  payload JSON NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'NEW',
  locked_by VARCHAR(128) NULL,
  locked_until DATETIME(3) NULL,
  claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  retry_count INT UNSIGNED NOT NULL DEFAULT 0,
  next_retry_at DATETIME(3) NULL,
  published_at DATETIME(3) NULL,
  last_error VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_event_id (event_id),
  KEY idx_outbox_lease (status, locked_until),
  KEY idx_outbox_status_retry (status, next_retry_at),
  KEY idx_outbox_aggregate (aggregate_type, aggregate_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inbox_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  consumer_name VARCHAR(128) NOT NULL,
  event_id CHAR(36) NOT NULL,
  event_type VARCHAR(128) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PROCESSING',
  error_message VARCHAR(512) NULL,
  processed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_consumer_event (consumer_name, event_id),
  KEY idx_inbox_status (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE idempotent_records (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  scope VARBINARY(512) NOT NULL,
  idempotency_key VARBINARY(512) NOT NULL,
  request_hash BINARY(32) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'IN_PROGRESS',
  response_code VARCHAR(64) NULL,
  response_body JSON NULL,
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_scope_key (scope, idempotency_key),
  KEY idx_idempotent_expire (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose StatementBegin
CREATE TRIGGER trg_outbox_events_bi
BEFORE INSERT ON outbox_events
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.event_version > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_version';
  END IF;
  IF NOT (COALESCE((NEW.status IN ('NEW','PUBLISHING','RETRY_WAIT','PUBLISHED','DEAD')), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_state';
  END IF;
  IF NOT (COALESCE(((NEW.status = 'PUBLISHING' AND NEW.locked_by IS NOT NULL AND NEW.locked_until IS NOT NULL) OR (NEW.status <> 'PUBLISHING' AND NEW.locked_by IS NULL AND NEW.locked_until IS NULL)), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_lease';
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_outbox_events_bu
BEFORE UPDATE ON outbox_events
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.event_version > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_version';
  END IF;
  IF NOT (COALESCE((NEW.status IN ('NEW','PUBLISHING','RETRY_WAIT','PUBLISHED','DEAD')), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_state';
  END IF;
  IF NOT (COALESCE(((NEW.status = 'PUBLISHING' AND NEW.locked_by IS NOT NULL AND NEW.locked_until IS NOT NULL) OR (NEW.status <> 'PUBLISHING' AND NEW.locked_by IS NULL AND NEW.locked_until IS NULL)), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_lease';
  END IF;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS trg_outbox_events_bu;
DROP TRIGGER IF EXISTS trg_outbox_events_bi;
DROP TABLE idempotent_records;
DROP TABLE inbox_events;
DROP TABLE outbox_events;
