-- +goose Up
-- 添加加密密钥字段，允许管理员在查看对话框中重复查看密钥
-- 密钥用 APP_KEY 进行 AES-256-GCM 加密，前端使用相同 APP_KEY 解密
ALTER TABLE api_keys ADD COLUMN key_encrypted BYTEA;

-- +goose Down
ALTER TABLE api_keys DROP COLUMN key_encrypted;
