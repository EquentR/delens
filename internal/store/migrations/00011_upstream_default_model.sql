-- +goose Up
-- 上游配置增加默认模型名（MC-02 补充）：主要用于连接测试构造形式上合法的探测请求。
-- 模型名在协议中是请求体的必填字段，空探测体无法验证上游是否真正接受请求。
ALTER TABLE upstream_configs
    ADD COLUMN default_model TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE upstream_configs
    DROP COLUMN default_model;
