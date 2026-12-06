# ADR-0009：管理 API 与 GUI 配置写入入口

- 状态：已接受
- 日期：2026-11-28
- 取代：ADR-0008 中"CLI 是唯一配置写入入口"的约定（CLI 保留为批量导入/导出手段，不再是唯一写入路径）

## 决策

在阶段一 CLI 写入入口的基础上，增加经管理员会话鉴权的 HTTP 管理 API，同时提供配套的管理控制台 GUI。管理 API 覆盖规则、自定义分类、问题档案、上游配置、调用方 API Key、配置导入导出和审计查询；OIDC 配置沿用已有的 `PUT /api/oidc`。

## 背景

ADR-0008 以"阶段一无管理控制台"为前提，把 CLI 定为唯一配置写入入口。阶段二的目标是让普通部署的配置操作可以在浏览器中完成，不要求操作者有数据库直接访问权限。CLI 保留，作为批量导入/导出和灾难恢复的手段。

## 核心设计决策

### 鉴权

- 所有管理 API 写接口仅需有效的管理员会话 Cookie，不额外要求近期重新认证。理由：本地密码认证是主要方式（见 ADR-0003 附录 D），会话存续期足以代表操作者的持续意图；过度强制重新认证对本地用户场景体验差。
- 状态变更接口统一要求 `X-DeLens-CSRF: 1` 和 `Content-Type: application/json`（沿用 ADR-0003 附录 C.4 的 CSRF 策略）。
- OIDC 配置变更（`PUT /api/oidc`）与其他配置接口鉴权要求相同，不再强制近期重新认证。

### 接口命名空间

所有管理 API 在 `/api/` 前缀下，与决策 API 入口 `/v1/` 明确区分。子路径示意：

| 资源 | 路径 |
|---|---|
| 规则 | `/api/rules` |
| 自定义分类 | `/api/categories` |
| 问题档案 | `/api/profiles` |
| 上游配置 | `/api/upstreams` |
| 调用方 API Key | `/api/api-keys` |
| 策略组 | `/api/policy-groups` |
| 配置导入 | `POST /api/config/import` |
| 配置导出 | `GET /api/config/export` |
| 审计事件 | `GET /api/audit-events` |
| OIDC 配置 | `PUT /api/oidc`（沿用） |
| 用户管理 | `/api/users`（沿用） |

### 写接口与 CLI 的关系

- 管理 API 的写操作复用 CLI 相同的校验、事务和通知链路（`ConfigStore.Apply`），保证"失败不产��部分写入"和热更新语义一致。
- 导入语义：GUI 导入与 CLI 一致，默认按键合并，提供 `prune` 参数对应 `--prune`；`dry_run` 参数对应 `--dry-run`，仅校验不写入。
- CLI 和管理 API 并发写入同一资源时，以数据库事务和版本号保证后写胜出；无乐观锁冲突提示（阶段一接受最后写入语义）。

### 调用方 API Key

- Key 格式：`dlns-` 前缀加 32 字节 base64url，全局唯一。`key_hash` 存 SHA-256 哈希用于鉴权点查；`key_encrypted` 存 `DELENS_APP_KEY` 经 AES-256-GCM（secrets.Cipher，AAD `delens/apikey/v1`）加密的密文。
- 签发时返回一次明文；因库中存有密文，列表接口由服务端解密后返回明文，管理员可在管理端重复查看（2026-11 设计变更：取代初版"一次性展示后不可再获取"的约定。密钥本身是签发给调用方的共享凭证，管理端可见不扩大信任边界；上游凭证仍只写不读，二者策略不同）。
- 携带方式：`Authorization: Bearer dlns-<base64url>`，兼容 OpenAI Decisions API 和 TypeSafe System One API 的调用方规范（两者均使用标准 Bearer 鉴权头）。
- 鉴权中间件作用在 `/v1/*` 路由上，检查 `Authorization` 头中的 Bearer 值的哈希是否存在于 `api_keys` 表且状态为 `active`，并将调用方密钥身份（`id`、`name`、`policy_group_id`）注入请求上下文用于策略解析与审计归因。
- 每个 API Key 可选绑定一个可复用的策略组（`policy_group_id`，默认 `null` 继承全局设置），并支持通过 `PUT /api/api-keys/:id/policy-group` 调整绑定关系；审计检索 `GET /api/audit-events` 支持按 `api_key_id` 过滤。
- 首版不实现轮换、过期和撤销历史；禁用（`status=disabled`）是唯一的失效操作。

### 上游配置（P1-5 修订为多端点账号池）

- 同一协议（`systemone`、`decisions`）可配置多个上游账号，存于 `upstream_accounts` 表（同协议内名称唯一）；两套协议池完全独立、互不转换或混用。凭证用 `DELENS_APP_KEY` AES-256-GCM 加密，新写记录 AAD 格式 `delens/upstream-account/<id>/v<key_version>`（迁移自旧表 `upstream_configs` 的存量密文保留 `legacy_protocol_aad` 兼容解密，再次更新时自动重签新 AAD）。
- 移除旧单端点环境变量/YAML 覆盖机制（不再支持 `DELENS_UPSTREAM_*_URL` / `*_API_KEY`），数据库为上游账号池的唯一配置来源；保留 `DELENS_UPSTREAM_TIMEOUT` 与 `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` 作为全局回落参数。
- 配置变更通过现有 `pg_notify` 通道触发上游账号池热更新（变更后保留同一 URL/凭证账号的正常断路状态或平滑重建池，配置彻底非法时保留旧客户端）。
- 启用开关与凭证缺失处理：`enabled = false` 或凭证为空的账号保留在配置列表中，但不进入活跃路由池；若某协议没有任何可用的启用凭证账号，调用按 `not_configured` 降级。
- 管理接口：
  - `GET /api/upstreams`：列出全部账号元数据（脱敏，含实时熔断状态摘要）；
  - `POST /api/upstreams`：新建上游账号；
  - `PUT /api/upstreams/:id`：更新账号（凭证三态：`nil` 保持不变、`""` 清除、非空替换）；
  - `DELETE /api/upstreams/:id`：删除账号；
  - `POST /api/upstreams/:id/enable` / `POST /api/upstreams/:id/disable`：启停账号；
  - `POST /api/upstreams/:id/test` 与 `POST /api/upstreams/test`：针对已保存账号或未保存草稿发送最小合法请求验证连通性与模型名，仅返回脱敏诊断（reachable/auth_rejected/http_error/network_error/not_configured），不解析业务结果，不记入审计。

## 后果

- 管理 API 打破了"CLI 唯一写入入口"的约定，配置变更不再强制有数据库直接访问权限。部署方可选择禁用管理界面（不启动前端）仍走 CLI 流程。
- 阶段二需补充：写接口的操作者记录（审计日志）、乐观锁冲突提示、管理 API 限速。
- 本 ADR 确定接口命名空间和鉴权模型；具体接口字段和分页策略在实现任务中细化，不在本文档约定。

## 已知缺口

- 配置变更无操作者审计记录（阶段一依赖数据库访问权限即为隐式审计，管理 API 下此约束消失）。
- 并发编辑无乐观锁提示，最后写入胜出。
- 管理接口无限速保护（依赖部署层的反向代理限速）。
