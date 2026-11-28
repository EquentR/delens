-- +goose Up
-- 上游配置（ADR-0009）：每协议一行，凭证以 DELENS_APP_KEY AES-256-GCM 加密存储。
-- 环境变量优先于本表；本表支持热更新（复用 delens_rules 通知通道）。
CREATE TABLE upstream_configs (
    protocol             TEXT        PRIMARY KEY
        CHECK (protocol IN ('systemone', 'decisions')),
    base_url             TEXT        NOT NULL DEFAULT '',
    timeout_ms           INTEGER     NOT NULL DEFAULT 0,
    credential_ciphertext BYTEA,
    key_version          INTEGER     NOT NULL DEFAULT 1,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE upstream_configs;
