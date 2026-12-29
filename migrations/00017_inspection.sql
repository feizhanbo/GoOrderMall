-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE inspection_cursor (
 stream VARCHAR(16) PRIMARY KEY,
 after_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
 version BIGINT UNSIGNED NOT NULL DEFAULT 0,
 next_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
INSERT INTO inspection_cursor(stream) VALUES ('inventory'),('order');
CREATE TABLE inspection_issue (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 stream VARCHAR(16) NOT NULL,
 source_id BIGINT UNSIGNED NOT NULL,
 rule_code VARCHAR(32) NOT NULL,
 biz_no VARCHAR(128) NOT NULL,
 owner_module VARCHAR(32) NOT NULL,
 advice VARCHAR(255) NOT NULL,
 evidence JSON NOT NULL,
 status VARCHAR(16) NOT NULL,
 detected_at DATETIME(3) NOT NULL,
 checked_at DATETIME(3) NOT NULL,
 UNIQUE KEY uk_issue(rule_code,biz_no),
 KEY pending(stream,status,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE inspection_history (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 issue_id BIGINT UNSIGNED NOT NULL,
 status VARCHAR(16) NOT NULL,
 evidence JSON NOT NULL,
 admin_id BIGINT UNSIGNED,
 reason VARCHAR(500),
 request_key BINARY(36),
 created_at DATETIME(3) NOT NULL,
 UNIQUE KEY uk_action(admin_id,request_key),
 KEY issue_history(issue_id,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE inspection_history;
DROP TABLE inspection_issue;
DROP TABLE inspection_cursor;
