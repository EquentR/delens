-- +goose Up
-- OIDC 配置：全局唯一一行，配置存数据库而非配置文件（ADR-0003）。
-- client secret 只保存应用级密钥加密后的密文；key_version 为密钥轮换预留。
CREATE TABLE oidc_config (
    singleton         BOOLEAN     PRIMARY KEY DEFAULT true CHECK (singleton),
    state             TEXT        NOT NULL
        CHECK (state IN ('uninitialized', 'configured_unverified', 'active')),
    issuer            TEXT        NOT NULL DEFAULT '',
    client_id         TEXT        NOT NULL DEFAULT '',
    secret_ciphertext BYTEA,
    key_version       INTEGER     NOT NULL DEFAULT 1,
    redirect_uri      TEXT        NOT NULL DEFAULT '',
    tenant_constraint TEXT        NOT NULL DEFAULT '',
    config_epoch      BIGINT      NOT NULL DEFAULT 0,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 预置唯一的一行，使初始化流程可以对其加行锁实现"一次性"语义。
INSERT INTO oidc_config (singleton, state) VALUES (true, 'uninitialized');

-- +goose Down
DROP TABLE oidc_config;