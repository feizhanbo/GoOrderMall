-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE order_seckill_link (
  request_no VARBINARY(64) NOT NULL PRIMARY KEY,
  order_no VARCHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  session_version BIGINT UNSIGNED NOT NULL,
  accepted_at DATETIME(3) NOT NULL,
  command_digest BINARY(32) NOT NULL,
  command_snapshot JSON NOT NULL,
  reservation_no VARCHAR(64) NULL,
  UNIQUE KEY uk_link_order(order_no),
  UNIQUE KEY uk_link_reservation(reservation_no),
  CONSTRAINT fk_link_order FOREIGN KEY (order_no) REFERENCES order_main(order_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_stream_quarantine (
  session_id BIGINT UNSIGNED NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  stream_id VARBINARY(64) NOT NULL,
  message_digest BINARY(32) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY(session_id,epoch,stream_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE seckill_stream_quarantine;
DROP TABLE order_seckill_link;
