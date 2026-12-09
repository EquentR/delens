-- +goose Up
-- 完全替换映射模式（ADR-0011）：问题档案新增合成许可；策略组注入模式放开 full_replace；
-- 审计事件新增调用方原题答案来源计数（仅数量，不含题号或原文）。
ALTER TABLE question_profiles
    ADD COLUMN synthesize BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE policy_groups DROP CONSTRAINT IF EXISTS policy_groups_injection_mode_check;
ALTER TABLE policy_groups ADD CONSTRAINT policy_groups_injection_mode_check
    CHECK (injection_mode IS NULL OR injection_mode IN ('append', 'replace', 'full_replace'));

ALTER TABLE audit_events
    ADD COLUMN caller_questions_forwarded   INTEGER NOT NULL DEFAULT 0 CHECK (caller_questions_forwarded >= 0),
    ADD COLUMN caller_questions_replaced    INTEGER NOT NULL DEFAULT 0 CHECK (caller_questions_replaced >= 0),
    ADD COLUMN caller_questions_synthesized INTEGER NOT NULL DEFAULT 0 CHECK (caller_questions_synthesized >= 0);

-- +goose Down
ALTER TABLE audit_events
    DROP COLUMN IF EXISTS caller_questions_synthesized,
    DROP COLUMN IF EXISTS caller_questions_replaced,
    DROP COLUMN IF EXISTS caller_questions_forwarded;

UPDATE policy_groups SET injection_mode = 'replace' WHERE injection_mode = 'full_replace';
ALTER TABLE policy_groups DROP CONSTRAINT IF EXISTS policy_groups_injection_mode_check;
ALTER TABLE policy_groups ADD CONSTRAINT policy_groups_injection_mode_check
    CHECK (injection_mode IS NULL OR injection_mode IN ('append', 'replace'));

ALTER TABLE question_profiles
    DROP COLUMN IF EXISTS synthesize;
