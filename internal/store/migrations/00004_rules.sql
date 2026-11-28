-- +goose Up
-- 规则表：规则的持久化定义。规则整体作为一个版本化集合被读取，运行时由各实例构建为不可变快照，
-- 请求路径不查询本表（ADR-0001）。pattern 是规则定义而非审计原文。
CREATE TABLE rules (
    id            TEXT        PRIMARY KEY CHECK (id <> ''),
    kind          TEXT        NOT NULL CHECK (kind IN ('allow', 'keyword', 'regex')),
    pattern       TEXT        NOT NULL CHECK (pattern <> '' AND octet_length(pattern) <= 1024),
    enabled       BOOLEAN     NOT NULL DEFAULT true,
    category_code TEXT        NOT NULL DEFAULT '',
    priority      INTEGER     NOT NULL DEFAULT 0,
    -- version 是该规则最近一次变更时的规则集版本；updated_at 是最近一次变更时间。
    version       BIGINT      NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 规则集版本：全局唯一一行，每次保存规则在同一事务内递增。
-- 对该行的更新同时充当写者之间的互斥锁，使并发保存串行化。
CREATE TABLE rules_revision (
    singleton  BOOLEAN     PRIMARY KEY DEFAULT true CHECK (singleton),
    version    BIGINT      NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO rules_revision (singleton) VALUES (true);

-- +goose Down
DROP TABLE rules_revision;
DROP TABLE rules;
