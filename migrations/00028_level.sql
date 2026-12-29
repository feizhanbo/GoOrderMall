-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE level_rule_version (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_code VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  active_key TINYINT GENERATED ALWAYS AS (IF(status='ACTIVE',1,NULL)) STORED,
  publisher BIGINT UNSIGNED NULL, publish_key VARBINARY(128), digest BINARY(32), reason VARCHAR(500),
  UNIQUE KEY uk_active(active_key), UNIQUE KEY uk_publish(publisher,publish_key),

  effective_from DATETIME(3) NOT NULL,
  effective_to DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_level_version (version_code),
  KEY idx_level_version_status (status, effective_from)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_rule (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  level_code VARCHAR(32) NOT NULL,
  level_name VARCHAR(64) NOT NULL,
  min_contribution_amount BIGINT UNSIGNED NOT NULL,
  weight BIGINT UNSIGNED NOT NULL,
  sort_order INT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_version_level (rule_version_id, level_code),
  UNIQUE KEY uk_version_threshold (rule_version_id, min_contribution_amount),
  CONSTRAINT fk_level_rule_version FOREIGN KEY (rule_version_id) REFERENCES level_rule_version(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_user (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  level_code VARCHAR(32) NOT NULL,
  level_name VARCHAR(64) NOT NULL,
  contribution_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_level_user (user_id),
  KEY idx_level_code (level_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_contribution_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  source_no VARCHAR(64) NOT NULL,
  order_no VARCHAR(64) NOT NULL, change_amount DECIMAL(21,0) NOT NULL,
  contribution_before BIGINT UNSIGNED NOT NULL,
  contribution_after BIGINT UNSIGNED NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_contribution_idempotency (idempotency_key),
  KEY idx_original(order_no,source_type), KEY idx_user_seq(user_id,id),
  KEY idx_contribution_user (user_id, created_at),
  UNIQUE KEY idx_contribution_source (source_type, source_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_change_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  from_level_code VARCHAR(32) NULL,
  to_level_code VARCHAR(32) NOT NULL,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  contribution_amount BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_level_change_user (user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO level_rule_version(id,version_code,status,effective_from) VALUES(1,'1','ACTIVE',UTC_TIMESTAMP(3));
INSERT INTO level_rule(rule_version_id,level_code,level_name,min_contribution_amount,weight,sort_order) VALUES
(1,'BASIC','普通会员',0,1,1),(1,'SILVER','白银会员',100000,2,2),(1,'GOLD','黄金会员',500000,3,3),(1,'PLATINUM','铂金会员',1000000,4,4);
CREATE TABLE order_contribution_fact(
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, kind VARCHAR(16) NOT NULL, source_no VARCHAR(64) NOT NULL,
 order_no VARCHAR(64) NOT NULL,user_id BIGINT UNSIGNED NOT NULL,amount BIGINT UNSIGNED NOT NULL,
 posted BOOLEAN NOT NULL DEFAULT FALSE,next_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY source_key(kind,source_no),KEY due(posted,next_at,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
INSERT INTO order_contribution_fact(kind,source_no,order_no,user_id,amount)
 SELECT 'PAID',order_no,order_no,user_id,paid_amount FROM order_main WHERE winning_payment_no IS NOT NULL AND paid_amount>0 AND paid_amount=payable_amount;
INSERT INTO order_contribution_fact(kind,source_no,order_no,user_id,amount)
 SELECT 'REFUND',r.refund_no,o.order_no,o.user_id,r.refund_amount FROM order_main o JOIN order_refund r ON r.order_no=o.order_no AND r.payment_no=o.winning_payment_no
 WHERE r.refund_kind='USER' AND r.status='SUCCEEDED' AND r.refund_amount>0;
INSERT INTO inspection_cursor(stream) VALUES ('level');
-- +goose Down
DELETE FROM inspection_cursor WHERE stream='level';
DROP TABLE order_contribution_fact;
DROP TABLE level_change_log;
DROP TABLE level_contribution_ledger;
DROP TABLE level_user;
DROP TABLE level_rule;
DROP TABLE level_rule_version;
