-- +goose Up
-- ADR-0010：自定义分类参与注入开关、全局追加/替换注入模式与调用方目标题观测缓存。

-- 1. 自定义分类新增 inject 开关；存量带回填映射的分类迁移为 inject = true，避免升级后线上注入静默失效。
ALTER TABLE categories
    ADD COLUMN inject BOOLEAN NOT NULL DEFAULT false;

UPDATE categories
SET inject = true
WHERE backfill IS NOT NULL AND backfill <> 'null'::jsonb;

-- 2. 全局配置单行表（与规则/分类/档案共用 rules_revision 版本与 delens_rules 热更新通道）。
CREATE TABLE gateway_settings (
    id             INTEGER     PRIMARY KEY CHECK (id = 1),
    injection_mode TEXT        NOT NULL DEFAULT 'append',
    version        BIGINT      NOT NULL DEFAULT 0,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO gateway_settings (id, injection_mode, version)
VALUES (1, 'append', 0)
ON CONFLICT (id) DO NOTHING;

-- 3. 调用方目标题观测缓存（仅存协议结构元数据，严禁写入原文或提示词，不计入配置集版本）。
CREATE TABLE observed_questions (
    protocol      TEXT        NOT NULL CHECK (protocol <> ''),
    question_id   TEXT        NOT NULL CHECK (question_id <> ''),
    kind          TEXT        NOT NULL CHECK (kind <> ''),
    source_type   TEXT        NOT NULL DEFAULT '',
    option_count  INTEGER     NOT NULL DEFAULT 0,
    level_count   INTEGER     NOT NULL DEFAULT 0,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (protocol, question_id, kind)
);

CREATE INDEX idx_observed_questions_last_seen ON observed_questions (last_seen_at DESC);

-- +goose Down
DROP TABLE observed_questions;
DROP TABLE gateway_settings;
ALTER TABLE categories DROP COLUMN inject;
