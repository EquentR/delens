-- +goose Up
-- 调用方 API Key（ADR-0009）：库中只存 SHA-256 哈希，明文仅签发时一次性展示。
-- 与上游凭证、管理会话是不同用途的凭据。
CREATE TABLE api_keys (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    key_hash    BYTEA       NOT NULL UNIQUE,
    name        TEXT        NOT NULL DEFAULT '',
    status      TEXT        NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'disabled')),
    created_by  BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    disabled_at TIMESTAMPTZ
);

-- +goose Down
DROP TABLE api_keys;
