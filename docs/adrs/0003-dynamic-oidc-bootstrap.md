# ADR-0003：OIDC 配置通过初始化界面动态管理

- 状态：已接受
- 日期：2026-11-28

## 背景

管理后台需要 OIDC，但部署时不应把 client secret 写入配置文件。系统还需要安全地引导首个管理员。

## 决策

OIDC 配置存储在 PostgreSQL，并使用应用级密钥加密 secret。未完成配置时只开放一次性初始化界面。初始化完成且 discovery、回调校验通过后，才开放 OIDC 登录。首个成功登录用户成为管理员，后续用户必须由管理员授权。OIDC 配置变更会使现有会话失效。

## 后果

首次部署需要一个安全可达的初始化入口和应用级加密密钥。数据库恢复必须同时恢复 OIDC 配置及其加密密钥，否则无法解密已有配置。

## 附录 A：初始化令牌、密钥与会话策略（2026-11-28）

ADR-0003 要求"安全可达的初始化入口"，但对任何可达者开放的初始化界面存在抢占风险：攻击者可以录入恶意身份提供方并成为首个管理员。补充决策如下：

- **初始化令牌**：实例首次启动且 OIDC 未配置时，生成一次性初始化令牌，仅在服务日志中打印一次，数据库只保存其哈希。初始化接口必须携带该令牌，错误令牌受限速；初始化完成后令牌作废。
- **应用密钥**：加密 client secret 的应用级密钥来自环境变量 `DELENS_APP_KEY`（32 字节，base64）。使用 AES-256-GCM，行 ID 与 `key_version` 作为附加认证数据；`key_version` 为密钥轮换预留，轮换的执行属于后续阶段。缺少或格式错误的密钥导致启动失败；库中已有配置但无法解密时启动失败，并提示需同时恢复数据库与密钥。
- **状态机**：`uninitialized → configured_unverified → active`，存于 `oidc_config` 单行；仅前两个状态开放初始化接口，`active` 后初始化接口返回 404。初始化的"一次性"由该行的行锁/比较交换保证。
- **client secret 只写不读**：任何响应、日志、错误信息都不回显。
- **会话**：随机 256 位令牌，数据库只存哈希，Cookie 为 HttpOnly、Secure、SameSite=Lax，并有空闲与绝对过期；OIDC 配置变更递增 `config_epoch`，使全部既有会话失效，配置变更需要管理员近期重新认证。
- **CSRF**：状态变更接口要求同站 Cookie、JSON 内容类型和自定义请求头。
- 库选型：`coreos/go-oidc/v3` 与 `golang.org/x/oauth2`（ADR-0006 附录 A）。

## 附录 B：初始化后端的实现细节（2026-11-28，TASK-19）

本附录细化附录 A，不改变其决策。

### B.1 初始化令牌

- 生成：256 位随机数，base64url（无填充）编码。服务每次启动时，若 `oidc_config` 不处于 `active`，就生成新令牌并**覆盖**库中旧哈希，仅在该次启动日志中打印一次；数据库只存 SHA-256 哈希（`init_token_hash`），明文无法找回，遗失时重启服务即可重新签发。`active` 后哈希清空，令牌作废，启动时也不再签发。
- 携带：请求头 `X-Init-Token`；比对使用常量时间比较。
- 限速：错误令牌采用全局固定窗口限速（每分钟最多 5 次失败，窗口内达到上限后，包括正确令牌在内的初始化请求一律返回 429，窗口结束后恢复）。选择全局而非按来源 IP，是因为部署在反向代理之后时来源 IP 不可信；令牌熵足够高，窗口锁定只会拖慢攻击者，代价是攻击者可以短暂拖延合法管理员。
- 假设单实例部署：多实例同时启动会互相覆盖令牌哈希，阶段一不支持。

### B.2 密钥、AAD 与轮换预留

- `DELENS_APP_KEY` 是 32 字节密钥的标准 base64 编码；缺失、非 base64 或长度不为 32 字节时，配置了数据库的服务启动失败。该值不进入 `config.Config`（配置结构不含密钥与 OIDC 字段），由 `internal/auth` 直接从环境读取，且不写入任何日志与错误信息。
- 密文格式：`nonce(12 字节) ‖ AES-256-GCM 密文`。AAD 为 `delens/oidc_config/<行 ID>/v<key_version>`，其中行 ID 目前恒为 `singleton`。因此密文无法被搬到其他行或其他密钥版本下解密。
- 阶段一只支持 `key_version = 1`；读到其他版本的行视为无法解密。轮换的执行（重加密、多密钥并存）属于后续阶段。
- 启动时若库中已有密文但无法解密，服务启动失败，提示"需同时恢复数据库与应用密钥"。

### B.3 状态机与一次性语义

| 当前状态 | 事件 | 下一状态 |
| --- | --- | --- |
| `uninitialized` | 提交配置（令牌正确、discovery 校验通过） | `configured_unverified` |
| `configured_unverified` | 重新提交配置 | `configured_unverified` |
| `configured_unverified` | 验证登录的回调校验通过 | `active` |
| `active` | 初始化类接口 | 404，不改变状态 |

- 提交配置时先读取行的 `init_revision`，在网络校验（discovery）完成后，事务内 `SELECT … FOR UPDATE` 并比较 `init_revision`，一致才写入并递增。并发提交基于同一 `init_revision`，因此只有一个成功，其余返回 409。
- `configured_unverified → active` 需要一次成功的"验证登录"：持令牌者调用 `POST /api/init/verify` 取得授权地址，IdP 回调 `redirect_uri` 对应的 `/auth/callback`，服务校验 `state`、ID Token（签名、`iss`、`aud`、`nonce`、`exp`）与租户/域约束，通过后以 `init_revision` 比较交换置为 `active` 并清除令牌哈希。回调校验产出的"已验证身份"交由 TASK-20 落库用户与会话（首个管理员应取自该身份，由 TASK-20 实现）。
- `GET /api/init/status` 始终可读，只返回阶段名，供前端决定进入初始化页还是登录页；`POST /api/init/*` 在 `active` 后返回 404；`/auth/*` 在非 `active` 时返回 409（`configured_unverified` 阶段仅 `GET /auth/callback` 用于上述验证回调）。

### B.4 校验与网络边界

- issuer 必须是 HTTPS；开发环境可设置 `DELENS_DEV_ALLOW_HTTP_ISSUER=true`，此时仅放宽到回环地址（`localhost`、`127.0.0.0/8`、`::1`）的 HTTP。discovery 文档的 `issuer` 必须与配置逐字一致，并必须包含 `authorization_endpoint`、`token_endpoint`、`jwks_uri`，这些端点同样要求 HTTPS（开发开关下放宽到回环）。
- 对外 HTTP 客户端：总超时 10 秒，响应体上限 1 MiB，重定向目标同样受 HTTPS 规则约束。discovery、JWKS、令牌端点共用该客户端。
- 租户/域约束格式（`tenant_constraint`）：为空表示不限制；否则是逗号分隔的条件列表，每个条件为 `名称=值1|值2`，全部条件需同时满足。`email_domain` 比较 `email` 的域名部分（要求 `email_verified` 不为 `false`）；其他名称比较 ID Token 中同名字符串声明（例如 `tid=<租户 ID>`、`hd=example.com`）。
- 授权码流程：`state`、`nonce` 为 128 位以上随机数，PKCE 使用 S256；流程记录保存于进程内存，有效期 10 分钟、一次性消费、数量有上限。client secret 只在令牌端点请求中使用。

### B.5 已知缺口

- 授权码流程记录在进程内存中，多实例部署需改为共享存储（阶段二）。
- 租户/域约束的具体取值格式依赖各 IdP 的声明约定（如 Microsoft 的 `tid`、Google 的 `hd`），尚未对真实 IdP 逐一核验，属于"待研究"。
- 持令牌者可以让服务访问其指定的 HTTPS 地址（issuer），未做内网地址（SSRF）过滤；初始化令牌是唯一的防线。
- `state` 与浏览器的绑定（Cookie）由登录流程（TASK-20）补充。
