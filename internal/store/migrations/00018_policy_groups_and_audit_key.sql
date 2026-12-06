-- +goose Up
-- 新增可复用策略组表，支持调用方 API Key 按策略组覆写注入模式、注入分类子集与盲测采样率，
-- 并为 audit_events 增加调用方密钥 ID 与名称归属字段（均不含密钥明文或请求原文）。
CREATE TABLE policy_groups (
    id                BIGSERIAL PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    description       TEXT NOT NULL DEFAULT '',
    injection_mode    TEXT CHECK (injection_mode IS NULL OR injection_mode IN ('append', 'replace')),
    category_codes    TEXT[],
    blind_sample_rate DOUBLE PRECISION CHECK (blind_sample_rate IS NULL OR (blind_sample_rate >= 0 AND blind_sample_rate <= 1)),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE api_keys
    ADD COLUMN policy_group_id BIGINT REFERENCES policy_groups (id) ON DELETE RESTRICT;

CREATE INDEX idx_api_keys_policy_group ON api_keys (policy_group_id) WHERE policy_group_id IS NOT NULL;

ALTER TABLE audit_events
    ADD COLUMN api_key_id BIGINT,
    ADD COLUMN api_key_name TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_audit_events_api_key_time ON audit_events (api_key_id, created_at DESC, id DESC) WHERE api_key_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_audit_events_api_key_time;
ALTER TABLE audit_events
    DROP COLUMN IF EXISTS api_key_name,
    DROP COLUMN IF EXISTS api_key_id;

DROP INDEX IF EXISTS idx_api_keys_policy_group;
ALTER TABLE api_keys
    DROP COLUMN IF EXISTS policy_group_id;

DROP TABLE IF EXISTS policy_groups;
