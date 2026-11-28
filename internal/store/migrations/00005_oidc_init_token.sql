-- +goose Up
-- 一次性初始化令牌（ADR-0003 附录 B）：库中只存 SHA-256 哈希，明文只在启动日志打印一次。
-- 初始化完成（active）后哈希清空，令牌作废。
-- init_revision 是初始化写入的乐观锁版本号：并发提交同一版本只有一个能成功。
ALTER TABLE oidc_config
    ADD COLUMN init_token_hash BYTEA,
    ADD COLUMN init_token_issued_at TIMESTAMPTZ,
    ADD COLUMN init_revision BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE oidc_config
    DROP COLUMN init_revision,
    DROP COLUMN init_token_issued_at,
    DROP COLUMN init_token_hash;
