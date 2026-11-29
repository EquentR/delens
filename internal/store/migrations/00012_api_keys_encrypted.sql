-- +goose Up
-- 添加加密密钥字段，支持管理员在管理端重复查看密钥明文。
-- 密钥在服务端用 APP_KEY 经 AES-256-GCM（secrets.Cipher，AAD=delens/apikey/v1）
-- 加密后落库；读取时由服务端解密返回，密钥材料不离开服务端。
ALTER TABLE api_keys ADD COLUMN key_encrypted BYTEA;

-- +goose Down
ALTER TABLE api_keys DROP COLUMN key_encrypted;
