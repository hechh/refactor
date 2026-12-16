-- 会话、登录声明消费、刷新证明与安全代次账本的首批 MySQL 结构。
-- 不设置指向管理状态表的外键或级联删除；本文件依赖 00001 的内部 ID 与租户键语义。
-- 时间列统一使用 UTC 语义的 DATETIME(6)，摘要列只保存 SHA-256 原始摘要，不保存令牌明文。

-- +goose Up
CREATE TABLE admin_sessions (
    session_id CHAR(32) NOT NULL,
    tenant_key VARCHAR(128) NOT NULL,
    account_id CHAR(32) NOT NULL,
    first_login_at DATETIME(6) NOT NULL,
    last_qualified_activity_at DATETIME(6) NOT NULL,
    absolute_expires_at DATETIME(6) NOT NULL,
    revoked_at DATETIME(6) NULL,
    revoke_reason VARCHAR(64) NOT NULL DEFAULT '',
    account_generation BIGINT UNSIGNED NOT NULL,
    super_admin_generation BIGINT UNSIGNED NOT NULL,
    security_generation BIGINT UNSIGNED NOT NULL,
    current_access_digest BINARY(32) NOT NULL,
    access_expires_at DATETIME(6) NOT NULL,
    current_refresh_digest BINARY(32) NOT NULL,
    refresh_rotated_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (session_id),
    UNIQUE KEY uk_admin_sessions_access_digest (tenant_key, current_access_digest),
    UNIQUE KEY uk_admin_sessions_refresh_digest (tenant_key, current_refresh_digest),
    KEY idx_admin_sessions_tenant_account_validity (tenant_key, account_id, revoked_at, absolute_expires_at, session_id),
    KEY idx_admin_sessions_tenant_live_review (tenant_key, revoked_at, absolute_expires_at, account_id, session_id),
    KEY idx_admin_sessions_tenant_absolute_expiry (tenant_key, absolute_expires_at, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_login_consumptions (
    tenant_key VARCHAR(128) NOT NULL,
    login_result_id VARCHAR(128) NOT NULL,
    union_id VARCHAR(128) NOT NULL,
    account_id CHAR(32) NOT NULL,
    session_id CHAR(32) NOT NULL,
    authenticated_at DATETIME(6) NOT NULL,
    consumed_at DATETIME(6) NOT NULL,
    security_generation BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (tenant_key, login_result_id),
    KEY idx_admin_login_consumptions_tenant_authenticated (tenant_key, authenticated_at),
    KEY idx_admin_login_consumptions_tenant_session (tenant_key, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_refresh_history (
    tenant_key VARCHAR(128) NOT NULL,
    session_id CHAR(32) NOT NULL,
    refresh_digest BINARY(32) NOT NULL,
    superseded_at DATETIME(6) NOT NULL,
    superseded_by_attempt_id VARCHAR(128) NOT NULL,
    PRIMARY KEY (tenant_key, refresh_digest),
    KEY idx_admin_refresh_history_tenant_session (tenant_key, session_id, superseded_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_refresh_retries (
    tenant_key VARCHAR(128) NOT NULL,
    session_id CHAR(32) NOT NULL,
    refresh_attempt_id VARCHAR(128) NOT NULL,
    source_refresh_digest BINARY(32) NOT NULL,
    protected_result MEDIUMBLOB NOT NULL,
    protection_key_id VARCHAR(128) NOT NULL,
    logical_expires_at DATETIME(6) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, session_id, refresh_attempt_id),
    KEY idx_admin_refresh_retries_tenant_expiry (tenant_key, logical_expires_at),
    KEY idx_admin_refresh_retries_tenant_session_expiry (tenant_key, session_id, logical_expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_security_states (
    tenant_key VARCHAR(128) NOT NULL,
    security_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    closed_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_security_evidence (
    tenant_key VARCHAR(128) NOT NULL,
    subject_type TINYINT UNSIGNED NOT NULL DEFAULT 0,
    subject_id VARCHAR(128) NOT NULL,
    security_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    accepts_traffic TINYINT(1) NOT NULL DEFAULT 0,
    rejects_old_credentials TINYINT(1) NOT NULL DEFAULT 0,
    can_reverify_qualification TINYINT(1) NOT NULL DEFAULT 0,
    observed_at DATETIME(6) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, subject_type, subject_id),
    KEY idx_admin_security_evidence_tenant_type_generation (tenant_key, subject_type, security_generation)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_review_work_items (
    tenant_key VARCHAR(128) NOT NULL,
    union_id VARCHAR(128) NOT NULL,
    reason TINYINT UNSIGNED NOT NULL DEFAULT 0,
    lease_owner VARCHAR(128) NOT NULL DEFAULT '',
    lease_expires_at DATETIME(6) NULL,
    attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
    last_attempt_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, union_id, reason),
    KEY idx_admin_review_work_items_claim (tenant_key, reason, lease_expires_at, union_id),
    KEY idx_admin_review_work_items_lease (tenant_key, lease_expires_at, union_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE IF EXISTS admin_review_work_items;
DROP TABLE IF EXISTS admin_security_evidence;
DROP TABLE IF EXISTS admin_security_states;
DROP TABLE IF EXISTS admin_refresh_retries;
DROP TABLE IF EXISTS admin_refresh_history;
DROP TABLE IF EXISTS admin_login_consumptions;
DROP TABLE IF EXISTS admin_sessions;
