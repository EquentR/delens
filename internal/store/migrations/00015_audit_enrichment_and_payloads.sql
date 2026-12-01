-- +goose Up
-- 审计日志可读性增强与可选触发载荷留存：
-- 1. audit_events 增加 matched_rule_patterns（命中规则词快照，来自管理员配置而非请求原文）；
-- 2. gateway_settings 增加 capture_triggered_payload（默认 false，显式开启后才留存触发阈值请求的完整内容）；
-- 3. 独立子表 audit_event_payloads，不污染 audit_events 主表结构与查询性能。

ALTER TABLE audit_events
    ADD COLUMN matched_rule_patterns TEXT[] NOT NULL DEFAULT '{}';

ALTER TABLE gateway_settings
    ADD COLUMN capture_triggered_payload BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE audit_event_payloads (
    trace_id     TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    protocol     TEXT        NOT NULL,
    request_body TEXT        NOT NULL,
    truncated    BOOLEAN     NOT NULL DEFAULT false,
    PRIMARY KEY (trace_id, created_at)
);

CREATE INDEX audit_event_payloads_created_idx ON audit_event_payloads (created_at DESC);

-- +goose Down
DROP TABLE audit_event_payloads;
ALTER TABLE gateway_settings DROP COLUMN capture_triggered_payload;
ALTER TABLE audit_events DROP COLUMN matched_rule_patterns;
