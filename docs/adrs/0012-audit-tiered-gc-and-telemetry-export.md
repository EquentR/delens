# ADR-0012：审计日志分层分开 GC 与外部采集外发（OTLP / Langfuse）

- 状态：已接受
- 日期：2026-12-09
- 修订：`docs/specs/decision-audit-gateway.md` §5.1、§6、§9（推进 `I-05` 中分层 TTL 清理策略，确立外部审计外发边界）
- 配套规格：`docs/specs/audit-gc-and-telemetry.md`

## 背景

DeLens 现已具备两级审计保留层级推导（[`audit.DeriveTier`](file:///home/raolejia/data/myprojects/delens/internal/audit/event.go#L83-L96)）：命中、拦截、降级与预算跳过归为 `long`，普通放行与盲测未触发归为 `short`，且 `audit_events` 已建有 `(created_at, retention_tier)` 索引，但尚无后台按层级执行差异化保留期限清理（GC）的能力。部署方需要能够分别配置命中日志与非命中日志的保留天数（例如命中保留 180 天、非命中保留 3 天），避免非命中流量长期占用存储同时保证合规追溯周期。

同时，部署方希望将审计结果外发至外部可观测性或 LLM 评测平台（通用 **OTLP** 与 **Langfuse**），支持按“命中外发”或“全部外发”过滤，并允许包含调用方原请求（含提示词）、注入自定义分类后的上游请求与上游判别结果，以及可选将 `QuestionResults` 转为 Langfuse Score。

该需求涉及三组强耦合的工程取舍：如何在不破坏 `audit_events` 零原文红线的前提下外发提示词与上游载荷、如何在既有 PostgreSQL 分区结构上低侵入实现两套 TTL 分开清理、以及如何统一或隔离通用 OTLP 与 Langfuse 的配置与传输实现。

## 决策

### 1. 配置存库与热更新，凭证独立 AAD 加密

“审计保留天数”与“外部采集配置”均存入 PostgreSQL，通过管理控制台 API/UI 读写，并复用既有 `rules_revision` 与 `LISTEN/NOTIFY`（`delens_rules` 通道）机制在各网关实例间热更新（与 `injection_mode`、`blind_sample_rate`、`capture_triggered_payload` 及上游账号池保持一致）。

- **否定静态 YAML / 环境变量方案**：部署方常需在运行期调整保留期、开关外发原文或切换采集端点/命中过滤；静态配置需重启生效且不便于安全轮换外发密钥。
- **凭证保护**：外部采集的自定义 HTTP Headers（通用 OTLP）与 Langfuse `secret_key` 统一通过 `DELENS_APP_KEY`（AES-256-GCM）加密存储；按 `internal/secrets` 规范使用独立 AAD 前缀 `delens/telemetry/v<version>`，不得复用上游账号或 OIDC 的 AAD；管理端读取接口只返回脱敏掩码或“已配置”标记，留空更新保留原密文。

### 2. 分层分开 GC：基于现有索引分批异步 `DELETE` + PG Advisory Lock

`audit_events` 现为按 `created_at` 的 `RANGE` 分区表（仅 `audit_events_default` 默认分区），且建有 `(created_at, retention_tier)` 复合索引。

- **决定**：采用**定时周期分批异步 `DELETE`**（每批限定条数、批间短暂让步）配合 PostgreSQL `pg_try_advisory_lock` 实现多实例互斥；`audit_event_payloads` 仅记录分类触发时的请求体，其清理生命周期**跟随 `long` 保留天数**。默认保留天数为 `long = 180`、`short = 3`（允许设为 `0` 表示禁用该层级自动 GC）。同时提供管理端立即触发 GC 与最近一次 GC 状态查询。
- **否定重建为 `(retention_tier, created_at)` 二级分区表方案**：虽然按分区 `DROP` 碎片最少，但需要重建 `audit_events` 主表并迁移存量数据，同时引入自动建删未来/历史分区守护任务及分区创建失败兜底复杂度。分批 `DELETE` 可直接利用既有 `(created_at, retention_tier)` 索引平滑上线，后续若吞吐规模确需分区裁剪，可在不改配置模型和外发契约的前提下演进存储层。

### 3. “命中”口径统一复用 `audit.DeriveTier == TierLong`

“长期保留”与外部采集的“命中外发”共享同一套命中定义，即 [`audit.DeriveTier`](file:///home/raolejia/data/myprojects/delens/internal/audit/event.go#L83-L96) 返回 `TierLong`：

- 规则命中（`route_state == HIT_UPSTREAM`）；
- 任一自定义分类触发（`QuestionResult.Triggered == true`）；
- 任意降级（`route_state == UPSTREAM_FALLBACK`、`Fallback == true` 或任一 `QuestionResult.Degraded == true`）；
- 因题数预算跳过分类注入（`route_reason == INJECTION_SKIPPED`）。

普通短路放行（`MISS_BYPASS`）、盲测采样未触发（`MISS_SAMPLED_UPSTREAM`）与普通转发（`MISS_FORWARD`）归为 `TierShort`（非命中）。统一口径可避免审计留存与外发平台之间出现“同一请求本地判长期、外发却被当非命中跳过”的认知分裂。

### 4. 外部采集采用单目标互斥，协议基于 OTLP/HTTP + Langfuse Score 补充接口

外部采集配置采用单目标互斥模式：`disabled` / `otlp` / `langfuse`（同一时刻仅启用一种）。

- **否定多目标同时扇出**：单目标可将配置表单、状态诊断、队列背压与测试校验收口于一条清晰管线，避免两个外部后端互相拖累或成倍放大内存载荷副本。
- **通用 OTLP**：优先实现 **OTLP/HTTP**（支持 `protobuf` 与 `json` 编码、可选 `gzip`），信号类型可选 `traces`（网关父 Span + 上游调用子 Span）或 `logs`（结构化 `LogRecord`），通过自定义 HTTP Headers 支持 Bearer/API-Key 等鉴权（OTLP/gRPC 留作后续按需扩展）。
- **Langfuse**：仅对接新版（v3/v4+）原生 **OTLP/HTTP Traces** 端点（`<base_url>/api/public/otel/v1/traces`，HTTP Basic Auth + `x-langfuse-ingestion-version: 4`），不再接入已逐步弃用的专有 `/api/public/ingestion` 批量接口。
- **Langfuse Score 可选转换**：因 OTLP 协议本身不承载 Langfuse Score，提供独立布尔开关 `export_scores`；开启后在 Trace 外发完成后异步调用 `POST /api/public/scores`，按 `QuestionResults` 为每条分类上报触发标志（`BOOLEAN`）及对应概率/等级/选项索引（`NUMERIC`），通过同一 `traceId` 与 `observationId` 关联。

### 5. 隐私隔离与主链路非阻塞

- **本地零原文原则不变（G4）**：[`audit.Event`](file:///home/raolejia/data/myprojects/delens/internal/audit/event.go#L55-L76) 与 `audit_events` 严禁增加自由文本或请求/响应原文列；本地原文留存仍仅受原有的 `capture_triggered_payload` 开关与 `audit_event_payloads` 表控制。
- **内存外发信封与独立队列**：仅当外部采集启用且当前请求满足外发过滤条件时，路由层在内存装配临时 `ExportEnvelope`（含 `audit.Event`、调用时间窗，以及受 `include_payloads` 开关控制的调用方原请求、最终响应和上游请求/响应），投递至**独立的有界异步外发队列**。
- **脱敏与截断边界**：`include_payloads` 为可显式控制的布尔开关；外发载荷仅含请求/响应体，**自动剥离调用方与上游 HTTP `Authorization` 等凭据头**；单字段按上限 `256 KiB`（合法 UTF-8 边界）截断并记录截断标记。外发队列满载或外部服务端异常时仅计数并限频告警，**绝不阻塞网关请求主链路，也不影响本地 `audit_events` 写入**。

## 后果

- **数据库**：扩展 `gateway_settings`（保留天数与 GC 调度状态或独立 `audit_gc_status` 状态行），新增 `telemetry_settings`（单行配置与加密密文），需同步更新 `internal/store/schemalint_test.go`（保持 `audit_events` 零原文白名单校验不变）。
- **运行时内存与网络**：开启 `include_payloads` 且选 `all` 全量外发时，在途队列会短暂持有 `≤ 256 KiB/字段` 的请求/响应快照，需通过独立有界队列容量控制内存上限。
- **信息缺口与核查边界**：通用 OTLP Collector 与 Langfuse 服务端（云端或不同自托管版本）对特定属性渲染、HTTP 限流与 `Scores` 接口细节需按实际部署版本核查；自动化测试通过本地 Mock HTTP 接收端与 Protobuf/JSON 契约测试覆盖，不对未实测的外部采集端吞吐做性能承诺。
