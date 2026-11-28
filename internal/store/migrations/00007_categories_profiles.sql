-- +goose Up
-- 自定义分类与问题档案：与规则一样是版本化的配置，运行时由各实例构建为不可变快照，
-- 请求路径不查询本表（ADR-0001）。
--
-- 配置集版本沿用 rules_revision 这一行：规则、分类、问题档案的任何写入都在同一事务内递增它，
-- 快照版本因此对三类配置统一。表名保留“规则”是历史原因，语义已扩展为“配置集版本”。
--
-- 校验由写入侧（仓库层与 CLI 导入）在事务内执行；这里的约束只保证基本形状，
-- 不枚举 kind、degrade 等取值，使校验规则升级后库中已有的分类仍可读出，
-- 由加载侧排除并告警（规格 §4.1），而不是让整张表不可读。
CREATE TABLE categories (
    code       TEXT        PRIMARY KEY CHECK (code <> ''),
    name       TEXT        NOT NULL,
    -- criteria 是判定标准（注入题的中立指令），不是审计原文。
    criteria   TEXT        NOT NULL,
    enabled    BOOLEAN     NOT NULL DEFAULT true,
    -- 优先级：数值越大越优先。
    priority   INTEGER     NOT NULL DEFAULT 0,
    -- 降级策略：open / close（ADR-0007 第 4 条）。
    degrade    TEXT        NOT NULL,
    -- 标准问题类型：binary / categorical / ordinal。
    kind       TEXT        NOT NULL,
    -- 协议中立的问题定义、逐协议覆盖、显式回填映射（risk.Category 的 JSON 形状）。
    question   JSONB       NOT NULL DEFAULT '{}',
    overrides  JSONB       NOT NULL DEFAULT '{}',
    backfill   JSONB       NOT NULL DEFAULT 'null',
    -- version 是该分类最近一次变更时的配置集版本；updated_at 是最近一次变更时间。
    version    BIGINT      NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 问题档案：声明“某协议的某个调用方问题的安全值”（ADR-0007 第 2 条）。
-- 匹配键 (protocol, question_id, kind) 唯一，与 risk.BuildProfiles 的冲突判定一致。
CREATE TABLE question_profiles (
    protocol    TEXT        NOT NULL CHECK (protocol <> ''),
    question_id TEXT        NOT NULL CHECK (question_id <> ''),
    kind        TEXT        NOT NULL CHECK (kind <> ''),
    -- 协议原生问题类型约束，空表示不约束。
    source_type TEXT        NOT NULL DEFAULT '',
    -- 以标准层表示的安全值（risk.Value 的 JSON 形状）。
    safe        JSONB       NOT NULL,
    version     BIGINT      NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (protocol, question_id, kind)
);

-- +goose Down
DROP TABLE question_profiles;
DROP TABLE categories;
