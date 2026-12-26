-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE user_user (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_no VARCHAR(64) NOT NULL,
  username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  mobile VARCHAR(20) NULL,
  email VARCHAR(128) NULL,
  password_hash VARCHAR(255) NOT NULL,
  nickname VARCHAR(64) NULL,
  avatar_url VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'NORMAL',
  last_login_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_no (user_no),
  UNIQUE KEY uk_username (username),
  UNIQUE KEY uk_mobile (mobile),
  UNIQUE KEY uk_email (email),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;


CREATE TABLE user_session (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 user_id BIGINT UNSIGNED NOT NULL,
 created_at DATETIME(3) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 revoked_at DATETIME(3) NULL,
 revoke_reason VARCHAR(32) NULL,
 updated_at DATETIME(3) NOT NULL,
 KEY idx_user_session_revoke(user_id,revoked_at),
 KEY idx_user_session_expire(expires_at),
 CONSTRAINT fk_user_session_user FOREIGN KEY(user_id) REFERENCES user_user(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
CREATE TABLE user_refresh_token (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 session_id BIGINT UNSIGNED NOT NULL,
 token_hash BINARY(32) NOT NULL,
 issued_at DATETIME(3) NOT NULL,
 used_at DATETIME(3) NULL,
 UNIQUE KEY uk_user_refresh_hash(token_hash),
 KEY idx_user_refresh_session(session_id),
 CONSTRAINT fk_user_refresh_session FOREIGN KEY(session_id) REFERENCES user_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE user_refresh_token;
DROP TABLE user_session;
DROP TABLE user_user;
