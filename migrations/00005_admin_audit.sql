-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE admin_account (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 password_hash VARCHAR(255) NOT NULL,
 status VARCHAR(32) NOT NULL DEFAULT 'NORMAL',
 last_login_at DATETIME(3) NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
 deleted_at DATETIME(3) NULL,
 UNIQUE KEY uk_admin_username(username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
CREATE TABLE admin_session (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 admin_id BIGINT UNSIGNED NOT NULL,
 created_at DATETIME(3) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 revoked_at DATETIME(3) NULL,
 revoke_reason VARCHAR(32) NULL,
 updated_at DATETIME(3) NOT NULL,
 KEY idx_admin_session_revoke(admin_id,revoked_at),
 KEY idx_admin_session_expire(expires_at),
 CONSTRAINT fk_admin_session_user FOREIGN KEY(admin_id) REFERENCES admin_account(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
CREATE TABLE admin_refresh_token (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 session_id BIGINT UNSIGNED NOT NULL,
 token_hash BINARY(32) NOT NULL,
 issued_at DATETIME(3) NOT NULL,
 used_at DATETIME(3) NULL,
 UNIQUE KEY uk_admin_refresh_hash(token_hash),
 KEY idx_admin_refresh_session(session_id),
 CONSTRAINT fk_admin_refresh_session FOREIGN KEY(session_id) REFERENCES admin_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_role (
 role_code VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY
) ENGINE=InnoDB;
CREATE TABLE admin_permission (
 permission_code VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY
) ENGINE=InnoDB;
CREATE TABLE admin_role_permission (
 role_code VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 permission_code VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 PRIMARY KEY(role_code,permission_code),
 FOREIGN KEY(role_code) REFERENCES admin_role(role_code),
 FOREIGN KEY(permission_code) REFERENCES admin_permission(permission_code)
) ENGINE=InnoDB;
CREATE TABLE admin_account_role (
 admin_id BIGINT UNSIGNED NOT NULL,
 role_code VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 PRIMARY KEY(admin_id,role_code),
 FOREIGN KEY(admin_id) REFERENCES admin_account(id),
 FOREIGN KEY(role_code) REFERENCES admin_role(role_code)
) ENGINE=InnoDB;
INSERT INTO admin_role VALUES ('SUPER_ADMIN'),('PRODUCT_OPERATOR'),('AUDITOR');
INSERT INTO admin_permission VALUES ('product.read'),('product.write'),('audit.read'),('admin.manage');
INSERT INTO admin_role_permission VALUES
 ('SUPER_ADMIN','product.read'),('SUPER_ADMIN','product.write'),('SUPER_ADMIN','audit.read'),('SUPER_ADMIN','admin.manage'),
 ('PRODUCT_OPERATOR','product.read'),('PRODUCT_OPERATOR','product.write'),('AUDITOR','audit.read');
CREATE TABLE audit_operation_log (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 event_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 operator_type VARCHAR(32) NOT NULL,
 operator_id BIGINT UNSIGNED NULL,
 module VARCHAR(64) NOT NULL,
 action VARCHAR(64) NOT NULL,
 target_type VARCHAR(64) NOT NULL,
 target_id VARCHAR(64) NOT NULL,
 reason VARCHAR(512) NOT NULL,
 request_id VARCHAR(64) NOT NULL,
 before_data JSON NULL,
 after_data JSON NULL,
 trace_id VARCHAR(64) NULL,
 occurred_at DATETIME(3) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_audit_event(event_id),
 KEY idx_audit_time(occurred_at,id),
 KEY idx_audit_operator(operator_id,occurred_at,id),
 KEY idx_audit_module(module,occurred_at,id),
 KEY idx_audit_target(target_id,occurred_at,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
-- +goose Down
DROP TABLE audit_operation_log;
DROP TABLE admin_account_role;
DROP TABLE admin_role_permission;
DROP TABLE admin_permission;
DROP TABLE admin_role;
DROP TABLE admin_refresh_token;
DROP TABLE admin_session;
DROP TABLE admin_account;
