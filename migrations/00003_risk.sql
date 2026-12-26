-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE risk_blacklist (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  subject_type VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject_value VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  reason VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
  starts_at DATETIME(3) NOT NULL,
  expires_at DATETIME(3) NULL,
  operator_id BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_blacklist_subject (subject_type, subject_value, status),
  KEY idx_blacklist_expire (status, expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE risk_rule (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  rule_code VARCHAR(64) NOT NULL,
  rule_name VARCHAR(128) NOT NULL,
  dimension VARCHAR(32) NOT NULL,
  window_seconds INT UNSIGNED NOT NULL,
  max_requests INT UNSIGNED NOT NULL,
  action VARCHAR(32) NOT NULL,
  config JSON NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_risk_rule_code (rule_code),
  KEY idx_risk_rule_status (status, dimension)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE risk_access_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NULL,
  ip_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  account_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  realm VARCHAR(16) NOT NULL,
  request_id VARCHAR(64) NOT NULL,
  device_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  scene VARCHAR(64) NOT NULL,
  rule_code VARCHAR(64) NULL,
  decision VARCHAR(32) NOT NULL,
  reason VARCHAR(512) NULL,
  trace_id VARCHAR(64) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_risk_user_created (user_id, created_at),
  KEY idx_risk_scene_decision (scene, decision, created_at),
  KEY idx_risk_ip_created (ip_hash, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO risk_rule(rule_code,rule_name,dimension,window_seconds,max_requests,action,config) VALUES
('AUTH_IP','认证 IP 滚动窗口','IP',60,30,'LIMIT','{"realms":["USER","ADMIN"],"scenes":["REGISTER","LOGIN","REFRESH"]}'),
('REGISTER_IP','注册 IP 滚动窗口','IP',3600,10,'LIMIT','{"realms":["USER","ADMIN"],"scenes":["REGISTER"]}'),
('PASSWORD_FAILURE','账户失败冷却','ACCOUNT',900,5,'COOLDOWN','{"realms":["USER","ADMIN"],"scenes":["LOGIN"],"cooldown_seconds":900}');

-- +goose Down
DROP TABLE risk_access_log;
DROP TABLE risk_rule;
DROP TABLE risk_blacklist;
