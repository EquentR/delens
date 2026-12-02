-- +goose Up
-- 全局配置增加盲测采样率（0~1 有限浮点数，默认 0 表示关闭），随配置快照热更新。

ALTER TABLE gateway_settings
    ADD COLUMN blind_sample_rate DOUBLE PRECISION NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE gateway_settings
    DROP COLUMN blind_sample_rate;
