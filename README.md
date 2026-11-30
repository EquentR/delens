# <img src="web/public/favicon.svg" alt="" width="32" height="32" align="top" /> DeLens / 决镜

[English](README.en.md) | [中文](README.md)

DeLens 是兼容 System One 和 Decisions 协议的决策 API 审计、成本控制与自定义风险分类网关。项目以 Go 单二进制为核心，使用 PostgreSQL 保存配置与审计数据，并内嵌 Vue 3 管理控制台。

支持任何兼容 System One 或 Decisions 协议的决策上游服务，不绑定特定调用方或上游提供商。

## 技术栈

- **后端**：Gin、GORM、pgx、zap、PostgreSQL 16+
- **前端**：Vue 3、Vite、Headless UI、Pinia
- **数据库迁移**：goose
- **详见**：[ADR-0006](docs/adrs/0006-tech-stack.md)

## 当前阶段

第一阶段已全部完成（TASK-01–TASK-22）：协议解析与适配（System One `POST /v1/systemone`、Decisions `POST /v1/decisions`）、规则引擎与快照热更新、自定义分类注入与回填、决策路由（五态：`HIT_UPSTREAM`、`MISS_SAMPLED_UPSTREAM`、`MISS_BYPASS`、`MISS_FORWARD`、`UPSTREAM_FALLBACK`）、上游客户端、审计事件写入、OIDC 初始化与会话、配置导入/导出。

第二阶段管理控制台已交付（MC-01–MC-05）：本地用户名+密码认证（OIDC 改为可选绑定）、调用方 API Key 鉴权、决策上游的数据库配置与连接测试、规则/分类/问题档案的浏览器编辑、配置导入导出与生效反馈、审计查询与运行总览。决策 API 入口（`/v1/*`）现在要求调用方携带 `Authorization: Bearer dlns-…` 密钥。

### 网关请求覆盖范围

**已支持（阶段一）**：

- `application/json` 正文且已验证问题类型（noul、predicate、choice、score）的请求：解析、抽取、规则匹配、分类注入/回填、降级与审计。
- 结构无效、含不支持特性、未知问题类型的 JSON 请求：原样透传上游（路由 `MISS_FORWARD`），不注入。
- 非 `application/json` 的 Content-Type（multipart/form-data 等）：**兜底透传**——网关不调用 Parse，直接创建透传请求（原因码 `UNSUPPORTED_FEATURE`），原始请求体连同原始 Content-Type 转发给上游，让上游返回原生错误；不注入、不短路。
- 未就绪（无快照）时返回 503，不转发任何请求。
- 请求体超过插件上限（System One 1 MiB，Decisions 16 MiB）时本地拒绝。

**未支持（阶段一明确范围外）**：

- 多端点、健康检查、轮询、重试（阶段二）。
- 跨协议运行时桥接（阶段一不做）。
- 流式（`stream: true`）、图片、`box` 等特性：当前均按透传处理，不解析不注入，由上游决定如何响应（路由原因码 `UNSUPPORTED_FEATURE`）。
- 不对字节级兼容（协议字段名、错误体格式）、省费率（短路占比）或性能数字作承诺；相关信息缺口见 `docs/plans/phase-1-implementation.md` §5.7。

## 本地开发

```powershell
go build ./...
go vet ./...
go test ./...                 # 单元测试与架构（import 方向）测试
go test -race ./...           # 竞态检测，需要 cgo（CI 在 Linux 上运行）
go test -bench . ./internal/benchmark/   # 基准脚手架（合成数据，仅供基线登记，无性能断言）
go run ./cmd/server serve     # 默认监听 :8080，GET /healthz 检查存活；配置了数据库时启动即自动迁移到最新版本
go run ./cmd/server migrate up      # 手动数据库迁移（up / down 回滚一步 / status）；serve 已自动迁移，日常无需单独执行
```

- 配置可来自 YAML 配置文件、环境变量（前缀 `DELENS_`）与命令行标志，优先级：命令行标志 > 环境变量 > 配置文件 > 默认值。配置文件用 `--config <file.yaml>` 或 `DELENS_CONFIG` 指定，示例见 [server.example.yaml](docs/examples/server.example.yaml)（含数据库连接、应用密钥、监听端口、上游地址与凭证等全部启动参数）；环境变量键的完整清单见 `internal/config`。
- 数据库：`docker compose -f docker-compose.dev.yml up -d` 启动本地 PostgreSQL 16，设置 `DELENS_DATABASE_URL=postgres://delens:delens@localhost:55432/delens?sslmode=disable`。集成测试使用 `DELENS_TEST_DATABASE_URL`（指向服务器的任意库，测试会创建并删除临时库），运行 `go test -tags integration ./...`；CI 缺少该变量时测试失败而非跳过。验收门槛测试（G1–G6）位于 `internal/acceptance`，同样带 `integration` 标签。
- 连接预算：`DELENS_DB_MAX_CONNS`（GORM 池）加 1 条 LISTEN 专用连接不得超过 `DELENS_DB_CONN_BUDGET`。
- OIDC 是可选的外部身份绑定，配置存数据库（管理控制台“系统”页或 `PUT /api/oidc`），不能通过环境变量或文件提供；认证以本地用户名+密码为主。
- 上游地址与凭证既可来自环境变量，也可在管理控制台“接入”页配置（数据库，加密存储，支持热更新）；**环境变量优先于数据库配置**。
- 环境变量（除上文已提及的外）：

  | 变量 | 默认值 | 说明 |
  | --- | --- | --- |
  | `DELENS_LOG_LEVEL` | `info` | 日志级别：`debug`、`info`、`warn`、`error`（亦可用 `--log-level`） |
  | `DELENS_LOG_FILE` | 空 | 日志文件路径；留空时仅以终端格式输出到 stdout，配置后同时以 JSON 格式写文件（亦可用 `--log-file`） |
  | `DELENS_LOG_ROTATION` | `true` | 是否开启日志文件按大小轮转 |
  | `DELENS_LOG_MAX_SIZE` | `100` | 单个日志文件轮转阈值（MiB） |
  | `DELENS_LOG_MAX_AGE` | `7` | 轮转旧日志保留天数（0 表示不按天数清理） |
  | `DELENS_LOG_MAX_BACKUPS` | `3` | 最多保留的轮转旧日志文件数（0 表示不限制数量） |
  | `DELENS_LOG_COMPRESS` | `true` | 是否对轮转后的旧日志进行 gzip 压缩归档 |
  | `DELENS_RULES_RECONCILE_INTERVAL` | `1m` | 规则快照周期对账间隔；通知丢失时的兜底重载 |
  | `DELENS_APP_KEY` | 无（必填） | 32 字节应用密钥的 base64 编码，用于加密存储 OIDC client secret；不写入日志 |
  | `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | 仅限本机开发：允许 issuer、discovery 与 redirect URI 使用回环地址的 HTTP |
  | `DELENS_DEV_INSECURE_COOKIE` | `false` | 仅限开发/内网 HTTP 调试：关闭会话 Cookie 的 `Secure` 属性（生产环境严禁开启） |
  | `DELENS_UPSTREAM_SYSTEMONE_URL` / `DELENS_UPSTREAM_DECISIONS_URL` | 空（未配置） | 各协议决策上游的完整请求地址（阶段一每协议一个端点，上游协议与调用协议一致）；不得内嵌用户名密码 |
  | `DELENS_UPSTREAM_SYSTEMONE_API_KEY` / `DELENS_UPSTREAM_DECISIONS_API_KEY` | 无 | 对应上游的凭证，以 `Authorization: Bearer` 发送；只从环境读取，不写入日志与审计。环境变量存在时覆盖数据库中的上游配置 |
  | `DELENS_UPSTREAM_TIMEOUT` | `30s` | 单次上游请求（含读取响应体）超时；默认值为实现选择，未经上游核实 |
  | `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `4194304` | 上游响应体大小上限（字节）；默认值为实现选择，未经上游核实 |
- 需要的 Go 版本以 `go.mod` 的 `go` 指令为准（当前为 1.26）。
- 前端位于 `web/`（Vue 3 + Vite + TypeScript，需要 Node.js 22+ 与 pnpm，可用 `corepack enable` 激活）。`pnpm run build` 会把产物输出到 `internal/webui/assets`，由 Go 二进制内嵌；未构建前端时服务仍可编译，访问 `/` 会看到“前端尚未构建”的占位页。
- 前端联调：先 `go run ./cmd/server serve` 启动后端（默认 `127.0.0.1:8080`），再在 `web/` 下执行 `pnpm install && pnpm run dev`，浏览器访问 Vite 地址（默认 `http://localhost:5173`）；`/api`、`/v1`、`/auth` 会被代理到 `http://127.0.0.1:8080`，如后端地址不同，设置环境变量 `DELENS_DEV_BACKEND`。
  - **开发注意事项（跨机 HTTP 访问 / Cookie）**：会话 Cookie 默认带有 `Secure` 属性，浏览器仅在 HTTPS 或 `localhost` / `127.0.0.1` 下保存和发送它。如果从另一台机器通过局域网 IP（如 `http://192.168.x.x:5173`）以纯 HTTP 访问，会出现登录返回 200 但随后请求返回 401 的情况。推荐使用 `ssh -N -L 5173:127.0.0.1:5173 <user>@<host>` 转发到本机 `http://localhost:5173`；若无法使用隧道或 HTTPS，可临时为后端设置 `DELENS_DEV_INSECURE_COOKIE=true`（严禁用于生产）。
- 前端检查：`pnpm run typecheck`、`pnpm test`、`pnpm run build`（均在 `web/` 下运行）。

### 手工冒烟：注册、登录与管理控制台

第二阶段起认证以本地用户名+密码为主，OIDC 是可选绑定（见 [ADR-0003 附录 D](docs/adrs/0003-dynamic-oidc-bootstrap.md)）。初始化不再需要一次性令牌，也不再要求预先配置 IdP。

1. 启动本地 PostgreSQL：`docker compose -f docker-compose.dev.yml up -d`，设置 `DELENS_DATABASE_URL`。`serve` 启动时会自动迁移，无需手动执行 `migrate up`。
2. 生成应用密钥并启动服务（PowerShell 示例，值为占位，勿提交）：`$env:DELENS_APP_KEY = [Convert]::ToBase64String((1..32 | % { [byte](Get-Random -Max 256) }))`；然后 `go run ./cmd/server serve`。
3. 浏览器打开站点首页：空库时自动进入注册页，设置首个本地管理员的用户名与密码（≥ 12 字符）。首个管理员创建后注册入口永久关闭。**部署时有责任在首次启动后尽快完成注册，或先以防火墙隔离服务**——注册端点在空库时无需任何凭证。
4. 登录后进入控制台：总览（快照/上游/审计统计）、配置（规则/分类/档案/导入导出）、接入（API Key 与上游）、审计（检索）、系统（用户与 OIDC 设置）。
5. 调用决策 API 前需在“接入”页签发调用方 API Key（明文仅展示一次），调用方以 `Authorization: Bearer dlns-…` 携带；未携带或密钥无效/已禁用会在处理请求体之前被拒绝。
6. 可选配置 OIDC：在“系统”中填写 issuer、client id/secret 与 redirect URI 并保存，discovery 校验通过后启用 OIDC 登录入口；更新或清除 OIDC 只使 OIDC 会话失效，本地密码会话不受影响。首次 OIDC 登录的用户处于待授权状态。
7. 开发者工具中检查：Application → Local Storage / Session Storage 里没有 secret 或会话令牌（会话只在 HttpOnly Cookie 中）；地址栏与请求 URL 不含 secret、令牌。

#### 旧版本升级

从第一阶段（OIDC 初始化令牌架构）升级的库：启动时的自动迁移会保留已有用户与授权状态，外部身份继续按 `(issuer, sub)` 匹配。由于旧库没有本地密码，管理员需要先通过仍可用的 OIDC 登录，在“用户管理”中为自己或他人**重置密码**以获得本地登录能力；若 OIDC 已不可用，需由运维直接在数据库中处理（联系维护者获取受控恢复步骤）。旧的初始化令牌流程已废弃。

### 配置导入与导出

规则、自定义分类与问题档案既可以在管理控制台的“配置”页编辑与导入导出，也可以通过 CLI 批量写入 PostgreSQL（CLI 保留为批量导入/导出与灾难恢复手段，见 [ADR-0009](docs/adrs/0009-management-api-gui-config-write.md)；ADR-0008 的“CLI 唯一写入入口”约定已被取代）。两者共用同一套校验、事务与热更新通知链路，写入语义一致。

```powershell
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run   # 只校验，不连接数据库
go run ./cmd/server config import docs/examples/config.import.example.json             # 校验 → 单个事务写入 → 通知各实例热更新
go run ./cmd/server config import config.json --prune                                  # 整体替换文件中出现的各节（会删除库中多余条目）
go run ./cmd/server config export --output backup.json                                  # 导出当前全部配置（UTF-8、LF）
```

文件是一个 JSON 对象，三个节都可省略（示例均为占位数据，不含真实凭证，完整示例见 [config.import.example.json](docs/examples/config.import.example.json)）：

```json
{
  "schema_version": 1,
  "rules": [
    { "id": "kw-example", "kind": "keyword", "pattern": "示例关键词", "enabled": true }
  ],
  "categories": [
    {
      "code": "fraud_risk", "name": "欺诈风险（示例）", "criteria": "判断内容是否涉及欺诈。",
      "enabled": true, "priority": 10, "degrade": "close", "kind": "binary", "question": {},
      "backfill": {
        "trigger": { "min_probability": 0.8 }, "target": { "id": "caller_q1" },
        "high_risk": { "probability": 1 }, "safe": { "probability": 0 }
      }
    }
  ],
  "profiles": [
    { "protocol": "systemone", "question_id": "caller_q1", "kind": "binary", "safe": { "probability": 0.02 } }
  ]
}
```

- **默认是按键合并**（规则按 `id`、分类按 `code`、问题档案按“协议+题号+类型”）：只新增与更新，**绝不删除**，部分文件不会误删已有配置；要禁用请把 `enabled` 设为 `false`。`--prune` 才会整体替换文件中**出现**的节（缺失的节不受影响；`"profiles": []` 配合 `--prune` 清空该节）。
- 校验失败（语法、未知字段、重复键、缺少 `enabled`、规则/分类/档案不合法）时**不写入任何内容**，并一次列出全部问题（序号从 1 开始）；写入事务内任何一步失败也会整体回滚。
- 文件格式是严格的：未知字段（含大小写不同的键）一律拒绝，因此无法写入密钥、原始请求/响应文本或 OIDC 配置。
- 导入成功后，运行中的实例通过 LISTEN/NOTIFY 热更新；库中已有但当前校验不通过的分类会被排除出快照并在日志中告警，其余配置继续生效。

## 文档

- [技术规格](docs/specs/decision-audit-gateway.md)
- [初始化计划](docs/plans/initialization.md)
- [研究资料](docs/research/)
- [架构决策](docs/adrs/)
- [领域词汇](CONTEXT.md)

## 开发约定

- 代码注释、文档和提交信息使用中文。
- Git 提交使用约定式提交格式，例如 `feat(protocol): 增加 System One 适配`。
- 提交类型和范围使用英文，提交说明使用中文。
- 所有对外协议变更必须同时更新规格、fixture 和测试。

## 许可证

本项目采用 Apache License 2.0 开源协议。详见 [LICENSE](LICENSE)。
