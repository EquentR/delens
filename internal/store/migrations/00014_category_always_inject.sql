-- +goose Up
-- 自定义分类新增 always_inject 显式开关：允许在未命中任何规则且未命中采样时，仍始终将该分类注入决策上游。

ALTER TABLE categories
    ADD COLUMN always_inject BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE categories DROP COLUMN always_inject;
