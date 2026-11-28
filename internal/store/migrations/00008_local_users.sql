-- +goose Up
-- 本地用户为主、OIDC 可选绑定（ADR-0003 附录 D）：
-- users 增加本地登录名与 bcrypt 密码哈希；sessions 区分认证来源，
-- 使 OIDC 配置变更可以只使 OIDC 会话失效而保留本地会话。
ALTER TABLE users
    ADD COLUMN username TEXT,
    ADD COLUMN password_hash TEXT;

-- 本地用户名唯一（可空：纯 OIDC 用户为 NULL，多个 NULL 不冲突）。
CREATE UNIQUE INDEX users_username_unique_idx ON users (username) WHERE username IS NOT NULL;

-- issuer/subject 唯一约束兼容本地用户：旧约束要求两列都非空，本地用户 issuer='local'、
-- subject=username，因此沿用旧约束即可，无需调整。

ALTER TABLE sessions
    ADD COLUMN auth_source TEXT NOT NULL DEFAULT 'oidc'
        CHECK (auth_source IN ('local', 'oidc'));

-- OIDC 状态机简化（附录 D.6）：'uninitialized' 语义改为 'unconfigured'，废弃 'configured_unverified'。
-- 必须先把旧值迁移到新值域，再收紧 CHECK：否则库中存量 'uninitialized' 行会违反新约束。
ALTER TABLE oidc_config DROP CONSTRAINT oidc_config_state_check;
UPDATE oidc_config SET state = 'unconfigured' WHERE state IN ('uninitialized', 'configured_unverified');
ALTER TABLE oidc_config ADD CONSTRAINT oidc_config_state_check
    CHECK (state IN ('unconfigured', 'active'));

-- 兼容旧库：既有行的 issuer/subject 保留，不强行回填 username（保持 NULL，表示纯 OIDC 用户）。

-- +goose Down
ALTER TABLE sessions
    DROP COLUMN auth_source;
DROP INDEX users_username_unique_idx;
ALTER TABLE users
    DROP COLUMN password_hash,
    DROP COLUMN username;
ALTER TABLE oidc_config DROP CONSTRAINT oidc_config_state_check;
UPDATE oidc_config SET state = 'uninitialized' WHERE state = 'unconfigured';
ALTER TABLE oidc_config ADD CONSTRAINT oidc_config_state_check
    CHECK (state IN ('uninitialized', 'configured_unverified', 'active'));
