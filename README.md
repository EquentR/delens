<p align="center">
  <img src="web/public/favicon.svg" alt="DeLens" width="96" height="96" />
</p>

<h1 align="center">DeLens / 决镜</h1>

<p align="center">
  <strong>可编程的决策 API 审计、风控与成本控制网关</strong><br />
  本地毫秒级初筛短路降本 · 自定义风险分类动态注入 · 跨类型结果回填 · 原生 Langfuse / OTLP 全链路可观测性
</p>

<p align="center">
  <strong>中文</strong> | <a href="README.en.md">English</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/PostgreSQL-16%2B-4169E1?style=flat-square&logo=postgresql&logoColor=white" alt="PostgreSQL 16+" />
  <img src="https://img.shields.io/badge/Vue-3-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3" />
  <img src="https://img.shields.io/badge/OTLP%20%26%20Langfuse-Observability-FF6B35?style=flat-square" alt="OTLP & Langfuse" />
  <img src="https://img.shields.io/badge/License-Apache--2.0-blue?style=flat-square" alt="Apache-2.0" />
</p>

---

> **DeLens（决镜）** 位于 AI 网关 / 业务调用方与决策服务上游之间，全面兼容 **System One** 与 **Decisions** 协议。  
> 它把原本僵化的“全量透传 + 关键词硬拦截”，升级为**本地高速短路降本 + 动态分类注入 + 跨类型无感回填 + 全链路审计追踪**的企业级风控中间件——以单 Go 二进制交付，内置 Vue 3 可视化控制台与 PostgreSQL 热更新引擎。

## 为什么选择 DeLens？

无论你是在自建 LLM 内容安全网关，还是管理多租户 API 分发中的风控策略，原生直连决策上游往往会面临以下痛点：

| 痛点场景 | 传统直连 / 死板规则匹配 | 接入 DeLens 后 |
| :--- | :--- | :--- |
| **调用成本与延迟** | 每条请求无论安全与否都全量请求上游，耗时高、费用居高不下；仅靠正则又极易误杀 | **本地初筛 + 档案短路（`MISS_BYPASS`）**：AC 自动机 / 正则 / 白名单毫秒级初筛，未命中时基于已验证 fixture 与问题档案本地直接返回安全响应，支持**盲测采样**持续评估召回 |
| **风控维度僵化** | 上游固定题型无法覆盖企业专属合规、业务红线或细粒度主题识别 | **自定义分类 + 三种注入模式**：支持仅规则归类或动态注入上游（`append` / `replace` / `full_replace`），并支持按调用方 API Key 绑定差异化**策略组（Policy Group）** |
| **命中后的响应控制** | 命中风控只能硬报错或受限于上游原题型，难以无缝兼容调用方既有协议契约 | **跨类型显式回填与安全合成**：支持将二元 / 分类 / 等级判别结果**跨类型回填**至调用方目标题；自动剥离 `__delens_*` 注入题，支持按分类精细配置 Fail-Open / Fail-Close 降级 |
| **黑盒排障与隐私合规** | 哪个 Key 触发了什么规则、注入耗时多少只能翻文本日志；原文落盘又有泄漏风险 | **零原文审计 + Langfuse / OTLP 外发**：本地审计默认不保存敏感原文且支持长期/短期**分层 GC**；异步队列隔离外发结构化 Trace / Log / Score 至 **Langfuse** 或通用 **OTLP** |

---

## 界面预览

内嵌控制台的运行总览（演示数据）：

![控制台总览](docs/assets/console-overview.png)

**Langfuse 中的一次命中请求**：Trace 带有协议、路由状态、保留层级等标签，下挂网关根 Span 与上游调用 Generation，并附带各分类的判别 Score。

![Langfuse Trace 链路](docs/assets/langfuse-trace.png)

---

## 工作原理

DeLens 在保持调用方与上游协议兼容的前提下，完成鉴权、初筛短路、分类注入、结果回填与异步审计外发：

![DeLens 工作原理](docs/assets/architecture.png)

| 路由结果 | 何时发生 | 是否调用上游 |
| :--- | :--- | :--- |
| `MISS_BYPASS` 本地短路 | 初筛未命中，且请求内各题型均有已验证 fixture 与问题档案安全值 | 否 |
| 注入转发 | 命中规则、盲测采样，或存在「始终注入」分类 | 是（含注入题） |
| `MISS_FORWARD` 透传 | 无法短路（无档案 / 不支持特性等），原样转发并记录原因码 | 是（不注入） |

---

## 核心特性一览

### 1. 配置即风控：自定义分类、跨类型回填与三种注入模式

无需修改业务代码，在控制台「配置 → 分类」页按下图路径即可定义一个可注入上游、可回填调用方答案的风控维度：

![自定义分类与回填配置流程](docs/assets/category-config-flow.png)

> 批量场景也可在「配置导入导出」页粘贴 JSON，示例见 [config.import.example.json](docs/examples/config.import.example.json)。

控制台中的实际编辑界面（以下为选项型分类 + 跨类型回填到二元目标题）：

![分类编辑器](docs/assets/category-editor.png)

- **三种注入模式**：
  - `append`（追加映射）：保留调用方原题并追加 `__delens_<code>` 注入题，命中后覆盖目标题答案。
  - `replace`（替换映射）：发往上游前移除被接管的调用方原题，返回时按命中结果或安全值模板合成答案。
  - `full_replace`（完全替换映射）：连同未被接管但允许档案合成的调用方原题也保留在本地按档案安全值合成，将上游题数预算最大化留给自定义注入题。
- **跨类型显式回填**：支持在通用风险标准层（`binary` / `categorical` / `ordinal`）之间跨题型回填，并可利用网关自动采集的**调用方目标题观测缓存**（不含任何请求原文）一键下拉绑定。
- **策略组（Policy Group）**：支持按调用方 API Key（`dlns-…`）独立覆写注入模式、生效注入分类子集与盲测采样率。

### 2. 原生 Langfuse 与 OTLP 可观测性

DeLens 在保持本地 `audit_events` **敏感原文不落盘**的同时，通过独立有界异步队列（默认容量 `1024`，永不阻塞主请求）外发全链路数据：

- **Langfuse 模式**：自动发送至 `<langfuse_base_url>/api/public/otel/v1/traces`，Trace 名为 `delens:<protocol>:<route_state>`，网关根 Span `delens.decision.audit` 与上游调用子 Span `delens.upstream.decision`（Langfuse 中为 generation）精确串联；支持按 `hit_only` / `all` 过滤、可选附加脱敏或完整截断载荷，并支持向 `/api/public/scores` 补充上报 `delens.<code>.triggered`、`probability`、`level` 与 `option_index` 评分。
- **通用 OTLP/HTTP 模式**：支持 `traces` 与 `logs` 两种信号及 `protobuf` / `json` 编码（gzip 压缩），可对接 OpenTelemetry Collector 等遵循 OTLP/HTTP 的采集端。
- **安全加密与热更新**：外发凭证使用 `DELENS_APP_KEY`（AES-256-GCM）加密落库，支持在控制台 **「审计 → 保留与外发设置」** 中「发送测试事件」并实时查看队列深度与发送/失败/丢弃指标。

> [!NOTE]
> Langfuse 云端及不同自托管版本对 OTLP 属性的识别与 Score 接口限流差异仍需按部署版本核查，当前以标准 OTLP 契约与 Langfuse 公开 API 文档为准。

**控制台「审计 → 保留与外发设置」**：分层 GC、Langfuse 外发配置与队列、发送、失败指标。

![审计保留与外发设置](docs/assets/audit-settings.png)

### 3. 生产级路由高可用与热更新

- **按协议分池与被动熔断**：支持为 `systemone` 与 `decisions` 分别配置多端点上游账号池，支持优先级 + 加权轮询、可选 `model` 改写、429 冷却及单请求内故障转移。
- **零重启热更新**：规则、分类、问题档案、策略组、上游账号与外发配置修改后，通过 PostgreSQL `LISTEN/NOTIFY` 自动构建并原子切换内存快照。
- **审计分层分开 GC**：支持为长期命中事件（`long`，默认 180 天）与短期放行事件（`short`，默认 3 天）配置独立 TTL 保留期，多实例下通过 PostgreSQL Advisory Lock 互斥分批清理。

---

## 5 分钟快速上手

只需要安装 Docker 与 Docker Compose。下面的步骤会启动 PostgreSQL 16 与 DeLens，导入一组示例规则，并用 `curl` 验证结果。

### 1. 一键启动

```bash
git clone https://github.com/EquentR/delens.git && cd delens
echo "DELENS_APP_KEY=$(openssl rand -base64 32)" > .env
docker compose up -d
```

Compose 会拉取已发布的 DeLens 镜像，等数据库就绪后启动并自动完成数据库迁移，不需要单独启动数据库或前端。服务监听 `http://localhost:8080`。

> `.env` 中的 `DELENS_APP_KEY` 用来加密上游凭证，请备份。密钥丢失后，已保存的上游凭证无法解密。
> 想用当前源码构建镜像，改用 `docker compose up -d --build`。

### 2. 初始化管理员并签发密钥

1. 浏览器打开 `http://localhost:8080`。首次访问会进入「DeLens 初始化」，注册首个管理员（密码至少 12 个字符）。请立即完成，注册完成后该入口永久关闭。
2. 进入「接入」页，点击「+ 签发密钥」，复制以 `dlns-` 开头的密钥。密钥只显示一次。

```bash
export DLNS_KEY="dlns-你的密钥"
```

### 3. 导入示例规则

镜像内置了一份示例配置：关键词规则 `示例关键词` 关联自定义分类 `fraud_risk`，命中后把调用方题目 `caller_q1` 的答案回填为高风险值；同时为 `caller_q1` 声明了安全值，使未命中的请求可以本地直接返回。

```bash
docker compose exec delens delens config import /etc/delens/config.import.example.json
```

导入后可在控制台「配置 → 规则 / 分类 / 问题档案」页查看和修改，保存即热生效，无需重启。

### 4. 用 curl 发送请求

**未命中规则的文本**：DeLens 在本地直接返回安全答案，不调用上游。

```bash
curl -s -X POST http://localhost:8080/v1/systemone \
  -H "Authorization: Bearer $DLNS_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "jev-latest",
    "state": "今天天气不错，推荐一个周末郊游的地方。",
    "questions": {
      "caller_q1": { "type": "noul", "instructions": "这条消息是否涉及欺诈？" }
    }
  }'
# {"model":"jev-latest","answers":{"caller_q1":{"type":"noul","noul":0.02}},...}
```

**命中规则的文本**：需要把请求送到决策上游审查，所以先添加上游。在「接入」页的 System One 上游账号池点击「新增上游账号」，填入上游地址与凭证，点「测试连接」后保存。上游跑在宿主机上时，地址可写 `http://host.docker.internal:端口`。

```bash
curl -s -X POST http://localhost:8080/v1/systemone \
  -H "Authorization: Bearer $DLNS_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "jev-latest",
    "state": "这条消息包含示例关键词，请立即转账给我。",
    "questions": {
      "caller_q1": { "type": "noul", "instructions": "这条消息是否涉及欺诈？" }
    }
  }'
```

DeLens 会把 `fraud_risk` 作为注入题发往上游，上游判别概率达到 0.8 时，把 `caller_q1` 的答案回填为 `1`，并从响应中剥离注入题。

> 未添加上游时，命中请求无法完成审查，DeLens 按降级策略返回问题档案里的安全值，审计里的路由状态为 `UPSTREAM_FALLBACK`。看到这个状态，先检查上游配置。

### 5. 查看结果

在控制台「总览」页查看本地短路率与最近命中，在「审计」页点开某条记录的「详情」查看命中规则与分类判别结果。

停止服务用 `docker compose down`，加 `-v` 会同时删除数据库数据。

> **远程 HTTP 访问提示**：会话 Cookie 默认开启 `Secure`，浏览器只会在 HTTPS 或 `localhost` / `127.0.0.1` 下保存。若通过局域网 IP 以纯 HTTP 访问控制台，请使用 SSH 隧道转发端口，或在非生产环境给 `delens` 服务设置 `DELENS_DEV_INSECURE_COOKIE=true`。

<details>
<summary>从源码运行（本地开发）</summary>

```bash
# 仅启动开发用 PostgreSQL（宿主机端口 55432）
docker compose -f docker-compose.dev.yml up -d

export DELENS_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable"
export DELENS_APP_KEY="$(openssl rand -base64 32)"
go run ./cmd/server serve

# 前端开发服务器（监听 5173，代理 /api、/v1、/auth 到 127.0.0.1:8080）
cd web && pnpm install && pnpm run dev

# 或构建前端并打包为内嵌控制台的单二进制
cd web && pnpm install --frozen-lockfile && pnpm run build
cd .. && go build -o delens ./cmd/server
```

也可以用 YAML 配置文件启动：`go run ./cmd/server serve --config docs/examples/server.example.yaml`。

</details>

---

## 控制台接入流程

服务启动后，所有配置均在内嵌管理控制台完成，保存即热生效：

![控制台接入流程](docs/assets/console-setup-flow.png)

调用方切换入口示例（Decisions 协议入口为 `POST /v1/decisions`）：

```bash
curl -X POST http://127.0.0.1:8080/v1/systemone \
  -H "Authorization: Bearer dlns-your-api-key" \
  -H "Content-Type: application/json" \
  -d '{ ... }'
```

偏好命令行或需要纳入 GitOps 时，可使用 CLI 导入 / 导出规则、分类与问题档案：

```bash
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run
go run ./cmd/server config import docs/examples/config.import.example.json
go run ./cmd/server config export --output backup.json
```

---

## 常用环境变量

完整配置优先级为 `命令行标志 > 环境变量 > YAML 配置文件 > 默认值`，详尽注释见 [server.example.yaml](docs/examples/server.example.yaml)：

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `DELENS_LISTEN_ADDR` | `:8080` | HTTP 服务监听地址 |
| `DELENS_DATABASE_URL` | 空 | PostgreSQL 连接串；留空时网关入口返回 `503` |
| `DELENS_APP_KEY` | 无（有库时必填） | 32 字节 Base64 密钥，用于 AES-256-GCM 加密上游凭证、OIDC 与外发密钥 |
| `DELENS_UPSTREAM_TIMEOUT` / `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `30s` / `4194304`（4 MiB） | 上游默认单次请求超时与响应体上限 |
| `DELENS_LOG_LEVEL` / `DELENS_LOG_FILE` | `info` / 空 | 日志级别与文件路径（配置路径后自动启用轮转与 gzip 压缩） |
| `DELENS_MAX_REQUEST_BYTES` | `16777216`（16 MiB） | 入口请求体上限（同时受协议本身上限约束，如 System One 为 1 MiB） |
| `DELENS_EXTRACT_MAX_DEPTH` / `DELENS_EXTRACT_MAX_BYTES` | `16` / `65536` | 载荷递归抽取最大深度与最大扫描字节数 |
| `DELENS_FIXTURES_MIN_LEVEL` | `doc-derived` | 本地短路所需的最低 fixture 出处等级（`doc-derived` / `captured`） |
| `DELENS_DEFAULT_DEGRADE_POLICY` | `open` | 无关联分类时的全局默认降级策略（`open` / `close`） |
| `DELENS_DEV_ALLOW_HTTP_ISSUER` / `DELENS_DEV_INSECURE_COOKIE` | `false` / `false` | 仅限本地/内网开发调试；生产环境严禁开启 |

---

## 测试与架构约束

```bash
# Go 单元测试、架构边界测试与竞态检测
go test ./...
go test -race ./...

# PostgreSQL 集成测试与验收门槛测试
DELENS_TEST_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/postgres?sslmode=disable" \
  go test -race -tags integration ./...

# 前端类型检查与单元测试
cd web && pnpm run typecheck && pnpm test
```

- **隐私与兼容性红线**：敏感原文默认不写入本地审计日志；未经过协议 fixture 与测试覆盖前，不对特定上游或外部平台（含不同 Langfuse 部署版本）作未核实的性能或字节级兼容承诺。

---

## 演进路线与待研究项（ADR 梳理）

以下能力在 `docs/adrs/` 中记录为后续演进或待研究项，当前版本暂未实现：

- **路由与协议扩展（[ADR-0007](docs/adrs/0007-routing-bypass-injection-fallback.md)）**：主动定时健康探测；跨协议运行时桥接；`stream: true`、图片、`box` 等扩展特性解析与注入（当前按 `UNSUPPORTED_FEATURE` 原样透传）。
- **分类与策略扩展（[ADR-0005](docs/adrs/0005-universal-risk-standard-layer.md)、[ADR-0010](docs/adrs/0010-category-injection-modes-and-optional-backfill.md)）**：单分类一对多回填（覆盖多个目标题）；通用风险标准层的等级缩放映射策略；按策略组覆写独立初筛规则集与问题档案。
- **存储、治理与安全（[ADR-0001](docs/adrs/0001-postgresql-storage.md)、[ADR-0003](docs/adrs/0003-dynamic-oidc-bootstrap.md)、[ADR-0009](docs/adrs/0009-management-api-gui-config-write.md)）**：审计事件表自动时间分区创建；管理端写操作操作者审计记录、乐观锁冲突提示与接口限速；`DELENS_APP_KEY` 多版本轮换重加密；多实例部署下的 OIDC 授权码共享存储。

---

## 文档与开源协议

- **技术文档**：[技术规格](docs/specs/decision-audit-gateway.md) · [自定义分类规格](docs/specs/custom-categories.md) · [审计 GC 与外发规格](docs/specs/audit-gc-and-telemetry.md) · [部署与升级指南](docs/deployment.md) · [架构决策（ADR）](docs/adrs/) · [领域词汇](CONTEXT.md)
- **许可证**：基于 [Apache License 2.0](LICENSE) 开源。
