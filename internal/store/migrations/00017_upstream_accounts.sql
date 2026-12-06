-- +goose Up
-- 将上游客端配置从单协议单行表升级为按协议分池的多账号表，支持优先级、权重、启停、可选模型改写与账号级加密 AAD。
CREATE TABLE upstream_accounts (
    id                    BIGSERIAL PRIMARY KEY,
    protocol              TEXT NOT NULL CHECK (protocol IN ('systemone', 'decisions')),
    name                  TEXT NOT NULL,
    base_url              TEXT NOT NULL DEFAULT '',
    timeout_ms            INTEGER NOT NULL DEFAULT 0 CHECK (timeout_ms >= 0 AND timeout_ms <= 120000),
    model                 TEXT NOT NULL DEFAULT '',
    priority              INTEGER NOT NULL DEFAULT 0,
    weight                INTEGER NOT NULL DEFAULT 1 CHECK (weight >= 1 AND weight <= 1000),
    enabled               BOOLEAN NOT NULL DEFAULT TRUE,
    credential_ciphertext BYTEA,
    key_version           INTEGER NOT NULL DEFAULT 1,
    legacy_protocol_aad   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (protocol, name)
);

CREATE INDEX idx_upstream_accounts_pool ON upstream_accounts (protocol, enabled, priority DESC, id ASC);

INSERT INTO upstream_accounts (
    protocol, name, base_url, timeout_ms, model, priority, weight, enabled,
    credential_ciphertext, key_version, legacy_protocol_aad, updated_at
)
SELECT
    protocol,
    'default',
    base_url,
    LEAST(GREATEST(timeout_ms, 0), 120000),
    default_model,
    0,
    1,
    TRUE,
    credential_ciphertext,
    key_version,
    TRUE,
    updated_at
FROM upstream_configs;

DROP TABLE upstream_configs;

-- +goose Down
CREATE TABLE upstream_configs (
    protocol              TEXT PRIMARY KEY CHECK (protocol IN ('systemone', 'decisions')),
    base_url              TEXT NOT NULL DEFAULT '',
    timeout_ms            INTEGER NOT NULL DEFAULT 0,
    credential_ciphertext BYTEA,
    key_version           INTEGER NOT NULL DEFAULT 1,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    default_model         TEXT NOT NULL DEFAULT ''
);

INSERT INTO upstream_configs (protocol, base_url, timeout_ms, credential_ciphertext, key_version, updated_at, default_model)
SELECT DISTINCT ON (protocol)
    protocol,
    base_url,
    timeout_ms,
    CASE WHEN legacy_protocol_aad THEN credential_ciphertext ELSE NULL END,
    key_version,
    updated_at,
    model
FROM upstream_accounts
ORDER BY protocol, enabled DESC, legacy_protocol_aad DESC, priority DESC, id ASC;

DROP TABLE upstream_accounts;
