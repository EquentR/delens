# DeLens / 决镜

[English](README.en.md) | [中文](README.md)

DeLens 是兼容 System One 和 Decisions 协议的决策 API 审计、成本控制与自定义风险分类网关。项目以 Go 单二进制为核心，使用 PostgreSQL 保存配置与审计数据，并内嵌 Vue 3 管理控制台。

支持任何兼容 System One 或 Decisions 协议的决策上游服务，不绑定特定调用方或上游提供商。

## 技术栈

- **后端**：Gin、GORM、pgx、zap、PostgreSQL 16+
- **前端**：Vue 3、Vite、Headless UI、Pinia
- **数据库迁移**：goose
- **详见**：[ADR-0006](docs/adrs/0006-tech-stack.md)

## 当前阶段

第一阶段已全部完成（TASK-01–TASK-22）：协议解析与适配（System One `POST /v1/systemone`、Decisions `POST /v1/decisions`）、规则引擎与快照热更新、自定义分类注入与回填、决策路由（五态：`HIT_UPSTREAM`、`MISS_SAMPLED_UPSTREAM`、`MISS_BYPASS`、`MISS_FORWARD`、`UPSTREAM_FALLBACK`）、上游客户端、审计事件写入、OIDC 初始化与会话、管理控制台、配置导入/导出。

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
go run ./cmd/server serve     # 默认监听 :8080，GET /healthz 检查存活
go run ./cmd/server migrate up      # 数据库迁移（up / down 回滚一步 / status）
```

- 配置只来自环境变量（前缀 `DELENS_`）与命令行标志，命令行优先；完整键见 `internal/config`。
- 数据库：`docker compose -f docker-compose.dev.yml up -d` 启动本地 PostgreSQL 16，设置 `DELENS_DATABASE_URL=postgres://delens:delens@localhost:55432/delens?sslmode=disable`。集成测试使用 `DELENS_TEST_DATABASE_URL`（指向服务器的任意库，测试会创建并删除临时库），运行 `go test -tags integration ./...`；CI 缺少该变量时测试失败而非跳过。验收门槛测试（G1–G6）位于 `internal/acceptance`，同样带 `integration` 标签。
- 连接预算：`DELENS_DB_MAX_CONNS`（GORM 池）加 1 条 LISTEN 专用连接不得超过 `DELENS_DB_CONN_BUDGET`。
- OIDC 配置不能通过环境变量或文件提供，只能通过初始化界面写入数据库。
- 环境变量（除上文已提及的外）：

  | 变量 | 默认值 | 说明 |
  | --- | --- | --- |
  | `DELENS_RULES_RECONCILE_INTERVAL` | `1m` | 规则快照周期对账间隔；通知丢失时的兜底重载 |
  | `DELENS_APP_KEY` | 无（必填） | 32 字节应用密钥的 base64 编码，用于加密存储 OIDC client secret；不写入日志 |
  | `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | 仅限本机开发：允许 issuer、discovery 与 redirect URI 使用回环地址的 HTTP |
  | `DELENS_UPSTREAM_SYSTEMONE_URL` / `DELENS_UPSTREAM_DECISIONS_URL` | 空（未配置） | 各协议决策上游的完整请求地址（阶段一每协议一个端点，上游协议与调用协议一致）；不得内嵌用户名密码 |
  | `DELENS_UPSTREAM_SYSTEMONE_API_KEY` / `DELENS_UPSTREAM_DECISIONS_API_KEY` | 无 | 对应上游的凭证，以 `Authorization: Bearer` 发送；只从环境读取，不写入日志与审计 |
  | `DELENS_UPSTREAM_TIMEOUT` | `30s` | 单次上游请求（含读取响应体）超时；默认值为实现选择，未经上游核实 |
  | `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `4194304` | 上游响应体大小上限（字节）；默认值为实现选择，未经上游核实 |
- 需要的 Go 版本以 `go.mod` 的 `go` 指令为准（当前为 1.26）。
- 前端位于 `web/`（Vue 3 + Vite + TypeScript，需要 Node.js 22+ 与 npm）。`npm run build` 会把产物输出到 `internal/webui/assets`，由 Go 二进制内嵌；未构建前端时服务仍可编译，访问 `/` 会看到“前端尚未构建”的占位页。
- 前端联调：先 `go run ./cmd/server serve` 启动后端（默认 `127.0.0.1:8080`），再在 `web/` 下执行 `npm ci && npm run dev`，浏览器访问 Vite 地址（默认 `http://localhost:5173`）；`/api`、`/v1`、`/auth` 会被代理到 `http://127.0.0.1:8080`，如后端地址不同，设置环境变量 `DELENS_DEV_BACKEND`。
- 前端检查：`npm run typecheck`、`npm test`、`npm run build`（均在 `web/` 下运行）。

### 手工冒烟：初始化与登录（TASK-21）

以下流程用于人工核对初始化与登录页面，使用占位数据；自动化测试不依赖真实 IdP。仓库内的假 OIDC 提供方（`internal/auth/fakeidp`）只供 Go 测试使用，不能独立运行，手工冒烟需要一个可访问的 OIDC 提供方（自建的 Keycloak、Dex 等，或真实 IdP）。

1. 启动本地 PostgreSQL 并迁移：`docker compose -f docker-compose.dev.yml up -d`，设置 `DELENS_DATABASE_URL`，运行 `go run ./cmd/server migrate up`。
2. 生成应用密钥并启动服务（PowerShell 示例，值为占位，勿提交）：`$env:DELENS_APP_KEY = [Convert]::ToBase64String((1..32 | % { [byte](Get-Random -Max 256) }))`；本机 HTTP 的 IdP 还需 `$env:DELENS_DEV_ALLOW_HTTP_ISSUER = 'true'`；然后 `go run ./cmd/server serve`。日志中会打印一次性初始化令牌，复制保存（只打印一次，遗失需重启服务）。
3. 在 IdP 中登记一个客户端，回调地址填 `http://localhost:8080/auth/callback`（与访问站点同源；`npm run dev` 联调时为 `http://localhost:5173/auth/callback`），记下 client id 与 client secret。
4. 浏览器打开站点首页：应自动进入 `/init`。表单提交空值应出现中文校验提示；填写 issuer（`https://idp.example.com` 之类占位）、client id、client secret（密码框）、redirect URI（已预填当前站点回调）、可选的租户/域约束（如 `email_domain=example.com`）与初始化令牌后提交。提交瞬间 client secret 输入框即被清空且不再回显；故意填错 issuer 时应显示 discovery 失败的中文提示。
5. 提交成功后页面出现“验证登录”步骤，点击“开始验证登录”跳转到 IdP，用将成为管理员的账号登录。回调完成后浏览器会停在 `/auth/callback` 并显示 `{"state":"active","verified":true}`，这是后端对验证回调的 JSON 响应，属正常现象；此时再打开站点首页，应进入首页，且访问 `/init` 会被重定向回首页。
6. 用另一个账号（无痕窗口）登录：应进入“等待管理员授权”页。回到管理员窗口打开“用户管理”，在该用户行的“操作”菜单中选择“授权”并确认；该用户刷新页面后进入首页。再“撤销”该用户并确认，其会话应立即失效。
7. 尝试撤销最后一名管理员应得到“不能撤销最后一名管理员”的中文提示（管理员自己的“撤销”菜单项为禁用状态）。
8. 开发者工具中检查：Application → Local Storage / Session Storage 里没有 secret 或会话令牌（会话只在 HttpOnly Cookie `delens_session` 中；Session Storage 可能出现 vue-router 的滚动位置键 `vue-router:scroll`，不含敏感数据）；地址栏与请求 URL 不含 secret、令牌。

> 本流程的页面行为由 Vitest（fetch mock）覆盖；与真实 IdP 的端到端联调尚未在自动化中执行。

### 配置导入与导出（TASK-13）

阶段一没有管理控制台，规则、自定义分类与问题档案通过 CLI 写入 PostgreSQL（[ADR-0008](docs/adrs/0008-phase1-config-import-cli.md)）。需要先 `migrate up` 并配置 `DELENS_DATABASE_URL`；不开放任何 HTTP 写接口。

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
