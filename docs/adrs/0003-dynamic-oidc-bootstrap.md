# ADR-0003：认证架构——本地用户为主、OIDC 可选绑定

- 状态：已更新（附录 D，2026-11-28）——原 OIDC 初始化令牌方案被本地管理员注册方案取代；OIDC 改为可选补充。
- 原始日期：2026-11-28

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
- ~~`state` 与浏览器的绑定（Cookie）由登录流程（TASK-20）补充。~~ 已在附录 C.1 补充。

## 附录 C：登录、会话与管理员授权（2026-11-28，TASK-20）

本附录细化附录 A/B，用户可见的最终策略见规格 §5.1。

### C.1 state 与浏览器绑定（补全 B.5）

- 每次授权流程（验证登录、登录、重新认证）生成 256 位随机绑定值；流程记录只保存其 SHA-256。绑定值通过 `delens_login` Cookie（HttpOnly、Secure、SameSite=Lax、`Path=/auth`，有效期同流程 TTL）下发给发起的浏览器，**不**进入授权 URL、日志或响应体。验证登录的绑定 Cookie 由 `POST /api/init/verify` 的响应下发。
- `CompleteAuthorization(ctx, state, code, binding)` 先消费 `state`（一次性），再常量时间比较绑定哈希，不一致返回 `binding` 原因，且不向令牌端点提交授权码。回调无论成败都清除该 Cookie。
- 这是对公开 API 的有意变更：`StartVerification`/`StartLogin` 返回 `Authorization{URL, Binding}`，`CompleteAuthorization` 增加 `binding` 参数，原先无绑定的调用路径不再存在。

### C.2 用户、会话与首个管理员

- 迁移 `00006_session_auth_time.sql` 仅为 `sessions` 增加可空的 `auth_time`；空闲过期复用 `last_seen_at`，绝对过期复用 `expires_at`。
- 登录回调的落库事务：`SELECT … FOR UPDATE` 锁定 `oidc_config` 行（与授权/撤销/配置变更共用同一把锁，彼此串行）→ 确认配置仍为 `active` 且 `init_revision` 与流程一致 → 判断**当前 issuer 下**是否已有活跃管理员 → 新建用户（无管理员则为 `is_admin=true, active`，否则 `pending`）或更新既有用户 → 清理过期会话 → 插入会话（当前 `config_epoch`）。无活跃管理员时，既有的非撤销用户登录也会被提升为管理员（更换 issuer 之后的自愈）。
- 管理员判定与"最后一名管理员"计数都限定在当前 issuer 的活跃管理员；阶段一管理员只能由首次登录产生，`grant` 只把用户置为 `active`，不提升为管理员（角色细分属阶段二）。撤销保留 `is_admin` 标志但用户不再活跃。
- 验证登录回调（`configured_unverified → active`）在激活之后立即落库验证者并创建会话，响应体保持 `{"state":"active","verified":true}`，会话经 Cookie 下发。

### C.3 重新认证与配置变更

- `auth_time` 来源：ID Token 的 `auth_time` 声明。普通登录时若提供方未报告则存 NULL，视为"未近期认证"——不以回调时间代替，因为提供方可能静默复用旧的单点登录会话。重新认证（`GET /auth/login?reauth=1`，仅管理员）带 `max_age=<窗口秒数>`，回调**自行**校验 `auth_time` 存在、不晚于当前时间 1 分钟（时钟偏差容忍）且在窗口（默认 5 分钟）内，不信任提供方一定遵守 `max_age`；通过后只刷新该会话的 `auth_time`，会话令牌不变。重新认证的身份（issuer+subject）必须与会话用户一致。
- `PUT /api/oidc`：近期认证检查 → 格式与 discovery 校验（均在写库之前）→ 事务内加锁，确认会话纪元仍等于当前纪元 → 写入新配置（`config_epoch`、`init_revision` 各 +1）并 `DELETE FROM sessions`。任一步失败数据库不变。

### C.4 CSRF

状态变更请求需 `X-DeLens-CSRF: 1` 与 `application/json`，与 SameSite=Lax Cookie 共同防护；GET 不得有副作用（`/auth/login` 仅生成流程记录，受 `maxFlows` 上限约束）。

### C.5 已知缺口

- **配置变更的锁死风险**：新配置 discovery 通过不代表令牌端点、client secret 或 redirect URI 可用；变更后全部会话失效，若新配置实际不可登录则无人能管理，需运维直接修改数据库恢复。阶段二可引入"先验证再切换"。
- **更换 issuer 后的抢占窗口**：新 issuer 下首个成功登录者成为管理员，变更完成到管理员重新登录之间，能通过新 IdP 认证的其他人可能先登录。初始化阶段由验证者天然成为首个管理员，不存在该窗口。
- Secure Cookie 在纯 HTTP 下依赖浏览器对 `localhost` 的特例（Chromium、Firefox 支持；Safari 不保证），生产应经 HTTPS 访问。未使用 `__Host-` Cookie 前缀。若开发环境或无 HTTPS 的局域网调试无法使用 `localhost`/SSH 隧道，可显式设置 `DELENS_DEV_INSECURE_COOKIE=true`（默认 `false`）放宽 Cookie 的 `Secure` 属性；严禁在公网或生产环境开启。
- 会话与授权流程记录均未做多实例共享（流程记录在内存，会话在库中因此多实例可用，但 `UpdateOIDC` 不会通知其他实例的内存流程；其 `init_revision` 校验会使其作废）。
- 登录接口 `/auth/login` 未做限速。

## 附录 D：本地用户为主、OIDC 可选绑定（2026-11-28）

本附录记录对原始决策的根本性修订，取代附录 A–C 中"OIDC 为首要认证来源"的假设。原附录保留供历史参考，不再适用于新的实现。

### D.1 决策变更

原 ADR-0003 以 OIDC 为首要认证来源，初始化令牌防止抢占。该设计的主要缺陷：OIDC 配置变更（issuer/secret/redirect_uri）会使全部会话失效，若新配置实际不可登录，系统进入无人可管理的死锁状态，需要直接操作数据库恢复。

**新决策**：DeLens 以本地用户名+密码为主要认证方式，OIDC 是可选的外部身份绑定手段。

### D.2 初始化流程（取代 B.3 状态机和一次性令牌）

- 服务首次启动且本地没有任何用户时，**仅开放注册端点** `POST /api/init/register`，无需任何令牌。
- 该端点只接受用户名（3–64 字符）、密码（≥ 12 字符）；密码 bcrypt 存储，`is_admin=true, status=active`。
- 首个管理员成功创建后，该端点永久关闭（返回 404）。之后只能通过现有管理员在管理界面创建或激活用户。
- 防抢占：注册端点只对能访问服务的网络位置开放，部署方有责任在首次启动时立即完成注册，或通过防火墙隔离。端点无令牌校验，但在已有管理员后立即关闭，窗口极短。

### D.3 本地用户模型（取代 TASK-19 中"首个管理员来自 OIDC 验证者"的假设）

```
users 表（补充字段，在阶段一迁移中追加）：
  password_hash       TEXT         NULL   -- bcrypt；NULL 表示纯 OIDC 用户
  username            TEXT UNIQUE  NULL   -- 本地登录名；NULL 表示纯 OIDC 用户
  oidc_issuer         TEXT         NULL   -- OIDC 绑定：issuer
  oidc_sub            TEXT         NULL   -- OIDC 绑定：sub
  UNIQUE(oidc_issuer, oidc_sub)
```

- 本地用户：`username` 和 `password_hash` 非空；OIDC 字段可空（代表尚未绑定）。
- OIDC 自动创建的用户：首次 OIDC 登录时，以 `oidc_issuer + oidc_sub` 创建用户，`status=pending`；`username` 由 IdP 返回的 `email`（@ 前）或 `preferred_username` 派生（唯一冲突时追加短后缀）；`password_hash=NULL`（无本地密码）。
- 管理员可在用户管理界面授权 `pending → active`，不支持 GUI 提升管理员角色（角色细分属阶段二）。

### D.4 登录流程

- **本地登录**：`POST /api/auth/login`，请求体为 `{username, password}`，bcrypt 对比，通过后签发会话 Cookie。
- **OIDC 登录**：`GET /api/auth/oidc/login`，条件：OIDC 已配置且处于 `active` 状态；否则返回 409（OIDC 不可用）。OIDC 回调成功后查询是否有对应本地用户：
  - 有且 `active`：签发会话，会话记录 `auth_source=oidc`。
  - 有且 `pending`：返回"待授权"提示，不签发会话。
  - 无：自动创建 `pending` 用户，返回"待授权"提示。
- 两种认证方式的会话共用 `sessions` 表，以 `auth_source` 区分（`local` / `oidc`）。

### D.5 OIDC 配置变更的会话影响（取代 C.3）

OIDC 变为可选配置，`PUT /api/oidc` 的会话失效策略调整：

- 仅删除 `auth_source=oidc` 的会话行。本地密码会话不受影响，管理员在 OIDC 切换过程中不会被踢出。
- 鉴权要求：与其他写接口一致，仅需有效的管理员会话，不要求近期重新认证。
- 附录 C.5 的"锁死风险"已消除：本地管理员始终可以登录，无需操作数据库恢复。

### D.6 `oidc_config` 状态机（简化）

OIDC 由"必须初始化"变为"可选配置"，状态机简化：

| 状态 | 含义 |
|---|---|
| `unconfigured` | 未配置 OIDC；OIDC 登录入口返回 409 |
| `active` | OIDC 已配置且验证通过；OIDC 登录入口可用 |

- 状态由管理员通过 GUI 配置或清除 OIDC 信息触发；配置提交时立即执行 discovery 校验，通过后置为 `active`，失败保持/回退到 `unconfigured`。
- 废弃原状态 `configured_unverified`（该状态依赖初始化令牌流程，已不再需要）。
- `init_token_hash`、`init_revision` 字段不再有业务意义，阶段二迁移时可移除；阶段一保留以避免破坏性迁移。

### D.7 已知缺口与调整

- 附录 B.5 "更换 issuer 后的抢占窗口"不再适用：OIDC 变更后首个登录的 OIDC 用户状态为 `pending`，需管理员授权才能操作，不会自动获得管理权。
- 本地密码无强制过期策略，管理员重置是唯一的密码变更路径（阶段一）。
- `/api/auth/login` 本地登录未做限速（与原 `/auth/login` 同等缺口，阶段二补充）。
- 本地用户名唯一性在 OIDC 派生时依赖 `email`/`preferred_username`，派生逻辑需防 SQL 注入与特殊字符（由 `username` 字段约束与校验层保证）。
