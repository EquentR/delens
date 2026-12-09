<p align="center">
  <img src="web/public/favicon.svg" alt="DeLens" width="96" height="96" />
</p>

<h1 align="center">DeLens / 决镜</h1>

<p align="center">
  <strong>中文</strong> | <a href="README.en.md">English</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/PostgreSQL-16%2B-4169E1?style=flat-square&logo=postgresql&logoColor=white" alt="PostgreSQL 16+" />
  <img src="https://img.shields.io/badge/Vue-3-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3" />
  <img src="https://img.shields.io/badge/TypeScript-6-3178C6?style=flat-square&logo=typescript&logoColor=white" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Vite-8-646CFF?style=flat-square&logo=vite&logoColor=white" alt="Vite" />
  <img src="https://img.shields.io/badge/Element%20Plus-2.14-409EFF?style=flat-square&logo=element&logoColor=white" alt="Element Plus" />
  <img src="https://img.shields.io/badge/License-Apache--2.0-blue?style=flat-square" alt="Apache-2.0" />
</p>

<p align="center">
  兼容 System One 与 Decisions 协议的决策 API 审计、成本控制与自定义风险分类网关。<br />
  以 Go 单二进制为核心，使用 PostgreSQL 存储配置与审计数据，并内嵌 Vue 3 管理控制台，支持任意兼容上述协议的决策上游。
</p>

---

## 核心特性

- **双协议适配**：支持 `POST /v1/systemone`（System One）与 `POST /v1/decisions`（Decisions），提供协议无关的通用风险标准层。
- **初筛与本地短路**：基于白名单 / 关键词 / 正则规则做文本初筛；未命中且请求中各题型均具备已验证 fixture 与「问题档案」安全值时本地直接返回安全响应（`MISS_BYPASS`），否则按策略透传上游（`MISS_FORWARD`），支持盲测采样评估召回。
- **自定义分类与注入模式**：支持「仅规则归类」与「参与上游注入」两类模式；全局支持**追加映射模式**（保留原题追加注入题）、**替换映射模式**（移除被接管的调用方原题并按结果合成返回）与**完全替换映射模式**（未被接管且问题档案允许合成的原题也不上送，按档案安全值作答，把题数预算留给注入题），支持显式回填与 Fail-Open / Fail-Close 降级。
- **动态热更新**：规则、自定义分类、问题档案与上游配置修改后通过 PostgreSQL `LISTEN/NOTIFY` 自动重载快照，无需重启网关。
- **内嵌管理控制台**：提供本地账号体系（可选绑定 OIDC）、调用方 API Key 签发与启停、上游配置与连通性测试、可视化规则/分类/档案管理与审计检索。

## 技术栈

- **后端**：Go 1.26、Gin、GORM、pgx v5、zap + lumberjack（日志轮转）、go-oidc / oauth2、PostgreSQL 16+
- **前端**：Vue 3、TypeScript、Vite、Element Plus、Headless UI、Pinia、Vue Router、Vitest
- **数据库迁移**：goose（服务启动时自动迁移）
- **详见**：[ADR-0006](docs/adrs/0006-tech-stack.md)

## 快速上手

### 1. 启动 PostgreSQL（开发环境）

```bash
docker compose -f docker-compose.dev.yml up -d
```

默认连接串为：`postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable`

### 2. 启动后端服务

配置数据库连接与 32 字节 Base64 应用密钥（用于加密存储上游凭证与 OIDC secret）：

```bash
export DELENS_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable"
export DELENS_APP_KEY="$(openssl rand -base64 32)"
go run ./cmd/server serve
```

> 也可使用 YAML 配置文件启动：`go run ./cmd/server serve --config docs/examples/server.example.yaml`。  
> 默认监听 `:8080`，启动时自动执行数据库迁移；`GET /healthz` 检查存活，`GET /readyz` 检查数据库与配置快照就绪状态。

### 3. 前端开发联调 / 构建内嵌产物

```bash
cd web
pnpm install
pnpm run dev        # 默认监听 5173，将 /api、/v1、/auth 代理到 http://127.0.0.1:8080
```

如需构建并内嵌到 Go 单二进制中：

```bash
cd web && pnpm run build
cd .. && go build -o delens ./cmd/server
```

> **开发注意事项（跨机 HTTP 访问 / Cookie）**：会话 Cookie 默认启用 `Secure`，浏览器仅在 HTTPS 或 `localhost` / `127.0.0.1` 下保存和发送。若从另一台机器通过局域网 IP 以纯 HTTP 访问，会出现登录返回 200 但后续请求返回 401 的情况。推荐使用 SSH 隧道 `ssh -N -L 5173:127.0.0.1:5173 <user>@<host>` 后访问 `http://localhost:5173`；若无法使用隧道或 HTTPS，可临时为后端设置 `DELENS_DEV_INSECURE_COOKIE=true`（严禁用于生产环境）。

## 使用方式

### 1. 初始化管理员
首次启动访问站点首页，空库时自动进入初始化页面，创建首个本地管理员账号（密码 ≥ 12 字符）。首个管理员创建完成后注册入口自动关闭；如需启用 OIDC 登录，可在控制台「系统」页配置。

### 2. 配置决策上游与签发 API Key
- 进入控制台 **「接入」** 页，填写 System One / Decisions 协议的上游地址与凭证并执行连接测试（环境变量中的上游配置优先级高于数据库）。
- 在同一页面点击 **「+ 签发密钥」** 创建调用方 API Key（格式为 `dlns-…`）。

### 3. 配置规则、自定义分类与问题档案
在控制台 **「配置」** 页（或通过 CLI `config import` / `config export`）管理：
- **规则**：配置关键词、正则表达式或白名单，决定哪些文本需要上送决策上游；支持批量导入关键词。
- **自定义分类**：配置企业自定义风险维度，可选择仅用于规则归类，或开启「参与注入」交由上游判定并回填结果；支持切换全局「追加 / 替换」注入模式。
- **问题档案**：为调用方自带题目声明标准层「安全值」，作为初筛未命中时本地短路（`MISS_BYPASS`）与 Fail-Open 降级的依据。

```bash
# CLI 批量导入 / 导出示例
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run
go run ./cmd/server config import docs/examples/config.import.example.json
go run ./cmd/server config export --output backup.json
```

### 4. 调用决策网关

调用方将原决策请求发往 DeLens，并携带签发的 API Key：

```bash
curl -X POST http://127.0.0.1:8080/v1/systemone \
  -H "Authorization: Bearer dlns-your-api-key" \
  -H "Content-Type: application/json" \
  -d '{ ... }'
```

Decisions 协议入口为 `POST /v1/decisions`。所有命中、短路、透传、注入与降级结果均可在控制台 **「审计」** 与 **「总览」** 页检索查看（敏感原文默认不写入审计日志）。

## 常用环境变量

完整配置说明与 YAML 示例见 [server.example.yaml](docs/examples/server.example.yaml)，配置优先级：`命令行标志 > 环境变量 > 配置文件 > 默认值`。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DELENS_LISTEN_ADDR` | `:8080` | HTTP 监听地址 |
| `DELENS_DATABASE_URL` | 空 | PostgreSQL 连接串；留空则网关不可用（返回 503） |
| `DELENS_APP_KEY` | 无（有库时必填） | 32 字节 Base64 密钥，用于加密存储上游凭证与 OIDC secret |
| `DELENS_UPSTREAM_TIMEOUT` / `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `30s` / `4194304`（4 MiB） | 上游默认单次请求超时与响应体上限（上游账号列表统一在控制台管理） |
| `DELENS_LOG_LEVEL` / `DELENS_LOG_FILE` | `info` / 空 | 日志级别与日志文件路径（配置文件路径后自动启用轮转归档） |
| `DELENS_MAX_REQUEST_BYTES` | `16777216`（16 MiB） | 请求体大小上限（网关入口同时受协议上限约束，如 System One 为 1 MiB） |
| `DELENS_EXTRACT_MAX_DEPTH` / `DELENS_EXTRACT_MAX_BYTES` | `16` / `65536` | 载荷递归文本抽取的最大深度与最大扫描字节数 |
| `DELENS_FIXTURES_MIN_LEVEL` | `doc-derived` | 短路所需的最低 fixture 出处等级（`doc-derived` / `captured`） |
| `DELENS_DEFAULT_DEGRADE_POLICY` | `open` | 无关联分类时的全局默认降级策略（`open` / `close`） |
| `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | 仅限本机开发：允许回环地址 OIDC 使用 HTTP |
| `DELENS_DEV_INSECURE_COOKIE` | `false` | 仅限开发/内网 HTTP 调试：关闭会话 Cookie 的 `Secure` 属性 |

## 常用测试命令

```bash
go test ./...                 # Go 单元测试与架构测试
go test -race ./...           # 竞态检测（需要 cgo）
DELENS_TEST_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/postgres?sslmode=disable" \
  go test -race -tags integration ./...   # PostgreSQL 集成测试与验收门槛测试
```

```bash
cd web && pnpm run typecheck && pnpm test
```

## 待实现与规划演进（ADR 梳理）

以下能力已在架构决策文档（`docs/adrs/`）中记录为后续演进项或待研究项，当前版本暂未实现，亦不对未核实的性能或字节级兼容性指标作对外承诺：

- **路由与上游高可用（[ADR-0007](docs/adrs/0007-routing-bypass-injection-fallback.md)）**
  - 主动定时健康探测（当前已支持同协议多端点账号池、优先级加权轮询、被动熔断与故障转移，暂不发送主动探测流量）；
  - 跨协议运行时桥接（当前仅支持同协议透传与注入，各协议上游池相互独立）；
  - 流式（`stream: true`）、图片、`box` 等扩展特性解析与注入（当前按 `UNSUPPORTED_FEATURE` 原样透传）。
- **自定义分类与策略扩展（[ADR-0005](docs/adrs/0005-universal-risk-standard-layer.md)、[ADR-0010](docs/adrs/0010-category-injection-modes-and-optional-backfill.md)）**
  - 跨类型回填（如二元分类回填到调用方多选题指定选项）与一对多回填（单分类覆盖多个目标题）；
  - 按调用方 API Key 绑定差异化策略集（独立规则集、注入分类集合与追加/替换模式，当前为全局生效）；
  - 通用风险标准层的等级缩放映射策略。
- **存储、审计与治理（[ADR-0001](docs/adrs/0001-postgresql-storage.md)、[ADR-0008](docs/adrs/0008-phase1-config-import-cli.md)、[ADR-0009](docs/adrs/0009-management-api-gui-config-write.md)）**
  - 审计事件表按时间自动分区、TTL 分层清理与写入队列可靠性保障；
  - 管理接口写操作的操作者审计记录、乐观锁冲突提示、管理 API 限速，以及 CLI 批量导入与单条写入的跨表引用校验统一。
- **认证与安全增强（[ADR-0003](docs/adrs/0003-dynamic-oidc-bootstrap.md)）**
  - 应用密钥（`DELENS_APP_KEY`）的多版本轮换与重加密（当前仅支持 `key_version = 1`）；
  - 多实例部署下的 OIDC 授权码流程共享存储；
  - 登录接口限速、GUI 管理员角色细分与提升，以及历史初始化遗留字段清理。

## 文档与开发约定

- **项目文档**：[技术规格](docs/specs/decision-audit-gateway.md) · [自定义分类规格](docs/specs/custom-categories.md) · [架构决策](docs/adrs/) · [领域词汇](CONTEXT.md)
- **开发约定**：代码注释、文档与提交信息使用中文；提交采用约定式提交（类型与 scope 使用英文，说明使用中文）；修改协议、数据模型或路由策略时先更新对应文档。

## 许可证

本项目采用 Apache License 2.0 开源协议，详见 [LICENSE](LICENSE)。
