-- +goose Up
-- 会话的认证时间（TASK-20）：IdP 报告的 ID Token auth_time。
-- 修改 OIDC 配置要求管理员"近期重新认证"：服务端比较 auth_time 与当前时间；
-- 提供方没有报告 auth_time 时为 NULL，视为未近期认证，必须走带 max_age 的重新认证流程。
-- 空闲过期使用既有的 last_seen_at，绝对过期使用 expires_at，因此无需新增列。
ALTER TABLE sessions
    ADD COLUMN auth_time TIMESTAMPTZ;

-- +goose Down
ALTER TABLE sessions
    DROP COLUMN auth_time;
