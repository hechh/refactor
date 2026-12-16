-- 管理状态、绑定、委派、事件与审计的首批 MySQL 结构。
-- 历史审计不设置指向活表的外键或级联删除；内部 ID 均由服务端生成 32 位小写十六进制值。
-- 时间列统一使用 UTC 语义的 DATETIME(6)，由调用方显式写入 UTC 时间。

-- +goose Up
CREATE TABLE admin_tenant_serializations (
    tenant_key VARCHAR(128) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_accounts (
    id CHAR(32) NOT NULL,
    tenant_key VARCHAR(128) NOT NULL,
    union_id VARCHAR(128) NOT NULL,
    name VARCHAR(255) NOT NULL DEFAULT '',
    avatar_url VARCHAR(1024) NOT NULL DEFAULT '',
    department VARCHAR(255) NOT NULL DEFAULT '',
    job_title VARCHAR(255) NOT NULL DEFAULT '',
    manually_disabled TINYINT(1) NOT NULL DEFAULT 0,
    qualification_state TINYINT UNSIGNED NOT NULL DEFAULT 0,
    super_admin_state TINYINT UNSIGNED NOT NULL DEFAULT 0,
    last_verified_at DATETIME(6) NULL,
    evidence_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
    account_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    super_admin_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
    binding_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_admin_accounts_tenant_union (tenant_key, union_id),
    KEY idx_admin_accounts_tenant_sort (tenant_key, created_at, id),
    KEY idx_admin_accounts_tenant_name (tenant_key, name, id),
    KEY idx_admin_accounts_tenant_manual_state (tenant_key, manually_disabled, created_at, id),
    KEY idx_admin_accounts_tenant_last_verified (tenant_key, last_verified_at, id),
    KEY idx_admin_accounts_tenant_qualification_review (tenant_key, qualification_state, last_verified_at, id),
    KEY idx_admin_accounts_tenant_super_admin_review (tenant_key, super_admin_state, last_verified_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_role_groups (
    id CHAR(32) NOT NULL,
    tenant_key VARCHAR(128) NOT NULL,
    name VARCHAR(255) NOT NULL,
    builtin_key VARCHAR(64) NULL DEFAULT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 0,
    permission_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    delegation_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_admin_role_groups_builtin (tenant_key, builtin_key),
    KEY idx_admin_role_groups_tenant_sort (tenant_key, created_at, id),
    KEY idx_admin_role_groups_tenant_name (tenant_key, name, id),
    KEY idx_admin_role_groups_tenant_enabled (tenant_key, enabled, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_group_permissions (
    tenant_key VARCHAR(128) NOT NULL,
    group_id CHAR(32) NOT NULL,
    permission_id VARCHAR(64) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, group_id, permission_id),
    KEY idx_admin_group_permissions_permission (tenant_key, permission_id, group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_group_members (
    tenant_key VARCHAR(128) NOT NULL,
    group_id CHAR(32) NOT NULL,
    account_id CHAR(32) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, group_id, account_id),
    KEY idx_admin_group_members_account (tenant_key, account_id, group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_group_delegates (
    tenant_key VARCHAR(128) NOT NULL,
    group_id CHAR(32) NOT NULL,
    account_id CHAR(32) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (tenant_key, group_id, account_id),
    KEY idx_admin_group_delegates_account (tenant_key, account_id, group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_audits (
    id CHAR(32) NOT NULL,
    tenant_key VARCHAR(128) NOT NULL,
    source VARCHAR(64) NOT NULL,
    actor_type VARCHAR(32) NOT NULL,
    actor_id VARCHAR(128) NOT NULL,
    action VARCHAR(64) NOT NULL,
    target_type VARCHAR(64) NOT NULL,
    target_id VARCHAR(128) NOT NULL,
    before_snapshot LONGTEXT NULL,
    after_snapshot LONGTEXT NULL,
    occurred_at DATETIME(6) NOT NULL,
    trace_id VARCHAR(128) NOT NULL DEFAULT '',
    PRIMARY KEY (id),
    UNIQUE KEY uk_admin_audits_tenant_id (tenant_key, id),
    KEY idx_admin_audits_tenant_time (tenant_key, occurred_at, id),
    KEY idx_admin_audits_tenant_target (tenant_key, target_type, target_id, occurred_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE admin_events (
    id CHAR(32) NOT NULL,
    tenant_key VARCHAR(128) NOT NULL,
    source VARCHAR(64) NOT NULL,
    event_id VARCHAR(128) NOT NULL,
    subject_union_id VARCHAR(128) NOT NULL DEFAULT '',
    event_occurred_at DATETIME(6) NOT NULL,
    decision VARCHAR(64) NOT NULL,
    decision_reason VARCHAR(255) NOT NULL DEFAULT '',
    evidence_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
    processed_at DATETIME(6) NOT NULL,
    trace_id VARCHAR(128) NOT NULL DEFAULT '',
    PRIMARY KEY (id),
    UNIQUE KEY uk_admin_events_tenant_source_event (tenant_key, source, event_id),
    KEY idx_admin_events_tenant_subject_time (tenant_key, subject_union_id, event_occurred_at, id),
    KEY idx_admin_events_tenant_time (tenant_key, event_occurred_at, id),
    KEY idx_admin_events_tenant_decision_time (tenant_key, decision, event_occurred_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- +goose Down
DROP TABLE IF EXISTS admin_events;
DROP TABLE IF EXISTS admin_audits;
DROP TABLE IF EXISTS admin_group_delegates;
DROP TABLE IF EXISTS admin_group_members;
DROP TABLE IF EXISTS admin_group_permissions;
DROP TABLE IF EXISTS admin_role_groups;
DROP TABLE IF EXISTS admin_accounts;
DROP TABLE IF EXISTS admin_tenant_serializations;
