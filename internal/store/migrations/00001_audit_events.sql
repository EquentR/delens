-- +goose Up
-- 审计事件：规范化的中间表示，不保存原始文本与完整上游响应（ADR-0001、规格 §6）。
-- 分区策略、TTL 清理、去重与队列可靠性属于待研究（阶段二）：此处仅声明为按 created_at 的
-- RANGE 分区父表并创建 default 分区，避免日后把普通表改造成分区表时重建。
-- 不创建任何时间分区，也不对分区、清理、吞吐做出承诺。
CREATE TABLE audit_events (
    id               BIGINT GENERATED ALWAYS AS IDENTITY,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    trace_id         TEXT        NOT NULL,
    protocol         TEXT        NOT NULL,
    route_state      TEXT        NOT NULL
        CHECK (route_state IN ('HIT_UPSTREAM', 'MISS_SAMPLED_UPSTREAM', 'MISS_BYPASS', 'MISS_FORWARD', 'UPSTREAM_FALLBACK')),
    route_reason     TEXT        NOT NULL DEFAULT '',
    matched_rule_ids TEXT[]      NOT NULL DEFAULT '{}',
    category_codes   TEXT[]      NOT NULL DEFAULT '{}',
    -- 自定义问题结果的结构化摘要（分类 code、标准类型、关键数值、是否触发/降级），不含原文。
    question_results JSONB       NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(question_results) = 'array'),
    upstream_model   TEXT        NOT NULL DEFAULT '',
    latency_ms       INTEGER     NOT NULL DEFAULT 0,
    fallback         BOOLEAN     NOT NULL DEFAULT false,
    retention_tier   TEXT        NOT NULL CHECK (retention_tier IN ('long', 'short')),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE audit_events_default PARTITION OF audit_events DEFAULT;

CREATE INDEX audit_events_trace_id_idx ON audit_events (trace_id);
CREATE INDEX audit_events_created_tier_idx ON audit_events (created_at, retention_tier);

-- +goose Down
DROP TABLE audit_events;