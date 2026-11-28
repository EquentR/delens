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

当前仓库处于方案审查与初始化阶段。第一阶段先固化协议边界、领域词汇、风险决策和可验证的性能基线，再实现最小可用的协议适配层与规则引擎。

## 本地开发

```powershell
go build ./...
go vet ./...
go test ./...                 # 单元测试与架构（import 方向）测试
go test -race ./...           # 竞态检测，需要 cgo（CI 在 Linux 上运行）
go run ./cmd/server serve     # 默认监听 :8080，GET /healthz 检查存活
go run ./cmd/server migrate up      # 数据库迁移（up / down 回滚一步 / status）
```

- 配置只来自环境变量（前缀 `DELENS_`）与命令行标志，命令行优先；完整键见 `internal/config`。
- 数据库：`docker compose -f docker-compose.dev.yml up -d` 启动本地 PostgreSQL 16，设置 `DELENS_DATABASE_URL=postgres://delens:delens@localhost:55432/delens?sslmode=disable`。集成测试使用 `DELENS_TEST_DATABASE_URL`（指向服务器的任意库，测试会创建并删除临时库），运行 `go test -tags integration ./...`；CI 缺少该变量时测试失败而非跳过。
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
