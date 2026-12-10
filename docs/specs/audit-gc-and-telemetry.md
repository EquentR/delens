# 审计日志分层 GC 与外部采集外发（OTLP / Langfuse）规格

- 关联决策：[ADR-0012](../adrs/0012-audit-tiered-gc-and-telemetry-export.md)
- 上级规格：[decision-audit-gateway.md](decision-audit-gateway.md) §5.1、§6、§9

---

## 1. 目标与范围

本规格定义 DeLens 两项审计增强能力：

1. **审计日志分层分开 GC**：按 `retention_tier`（`long` / `short`）对 `audit_events` 执行差异化过期清理（默认长期 180 天、短期 3 天），联动清理 `audit_event_payloads`，支持热更新保留天数、多实例互斥、后台周期调度与管理端手动触发及状态展示。
2. **外部审计采集外发（OTLP / Langfuse）**：在保持本地 `audit_events` 零原文约束（G4）的前提下，通过独立异步有界外发管道，将审计事件及可选载荷（调用方原请求、自定义分类注入后上游请求、上游判别结果与最终响应）外发至通用 OTLP/HTTP 服务或新版 Langfuse 平台，并支持连通性测试与运行时队列指标展示。

---

## 2. 配置模型、加密与热更新

### 2.1 审计保留配置（扩展 `gateway_settings`）

在单行表 `gateway_settings`（`id = 1`）原有 `capture_triggered_payload` 基础上扩展：

| 字段 | 类型 | 默认值 | 合法范围 | 说明 |
| --- | --- | --- | --- | --- |
| `retention_long_days` | `INTEGER` | `180` | `0 .. 3650` | `long` 层级与 `audit_event_payloads` 的保留天数；`0` 表示禁用该层级自动 GC |
| `retention_short_days` | `INTEGER` | `3` | `0 .. 3650` | `short` 层级的保留天数；`0` 表示禁用该层级自动 GC |

- 写入时沿用 `SettingsStore` 事务语义：校验参数 → 递增 `rules_revision` → 更新 `gateway_settings` → 发送 `pg_notify('delens_rules', ...)`。

### 2.2 外部采集配置（新增 `telemetry_settings` 单行表）

使用单行表 `telemetry_settings`（`id = 1`）保存单目标互斥配置：

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `mode` | `TEXT` | `'disabled'` | `'disabled'` \| `'otlp'` \| `'langfuse'` |
| `export_scope` | `TEXT` | `'hit_only'` | `'hit_only'`（仅 `TierLong`） \| `'all'`（全部请求） |
| `include_payloads` | `BOOLEAN` | `true` | 是否外发原请求、注入后上游请求及上游/最终响应（关闭时仅发结构化审计元数据） |
| `max_payload_bytes` | `INTEGER` | `262144` | 单个载荷文本字段截断上限（字节），合法范围 `1024 .. 1048576`（默认 256 KiB） |
| `otlp_endpoint` | `TEXT` | `''` | 通用 OTLP/HTTP 端点 URL（仅允许 `http` / `https`） |
| `otlp_signal` | `TEXT` | `'traces'` | `'traces'` \| `'logs'` |
| `otlp_encoding` | `TEXT` | `'protobuf'` | `'protobuf'` \| `'json'` |
| `otlp_headers_ciphertext` | `BYTEA` | `NULL` | 加密存储的自定义 HTTP Headers JSON（`map[string]string`） |
| `langfuse_base_url` | `TEXT` | `''` | Langfuse 服务根地址（如 `https://cloud.langfuse.com`，仅允许 `http` / `https`） |
| `langfuse_public_key` | `TEXT` | `''` | Langfuse Public Key（明文标识，写入界面可回显） |
| `langfuse_secret_ciphertext` | `BYTEA` | `NULL` | 加密存储的 Langfuse Secret Key |
| `langfuse_export_scores` | `BOOLEAN` | `false` | 是否额外调用 `/api/public/scores` 将 `QuestionResults` 转为 Score |
| `key_version` | `INTEGER` | `1` | 凭证加密密钥版本号 |
| `version` | `BIGINT` | `0` | 关联配置版本号 |
| `updated_at` | `TIMESTAMPTZ` | `now()` | 最近更新时间 |

**校验与安全约束**：
- **加密与 AAD**：`otlp_headers_ciphertext` 与 `langfuse_secret_ciphertext` 使用 `DELENS_APP_KEY` AES-256-GCM 加密，专用 AAD 为 `delens/telemetry/v<key_version>`（不复用 `upstream-account` 或 `oidc` 前缀）。未配置 `DELENS_APP_KEY` 时拒绝保存含敏感凭证的外发配置（与现有凭证加密行为一致）。
- **只写不读与局部留空语义**：`GET /api/config/telemetry` 绝不返回解密后的 `secret_key` 或 OTLP Header 值，仅返回：
  - `has_langfuse_secret: bool`
  - `otlp_header_names: []string`（仅返回 Header 键名列表，值脱敏为已配置标志）
  - `PUT` 请求中 `langfuse_secret_key` 为空字符串或 `otlp_headers` 某键显式标记保留时保留旧密文；提供显式清除标志或清空操作时清除对应密文。
- **URL 与路径规则**：
  - `mode != 'disabled'` 时对应端点（`otlp_endpoint` / `langfuse_base_url`）必填且须为合法 `http://` 或 `https://` URL（允许内网地址，以便对接集群内 OTel Collector 或自托管 Langfuse）。
  - 通用 OTLP URL 补全：若 `otlp_endpoint` 已以 `/v1/traces` 或 `/v1/logs` 结尾则直接使用；否则自动按 `otlp_signal` 追加 `/v1/traces` 或 `/v1/logs`（对齐 OTel `OTEL_EXPORTER_OTLP_ENDPOINT` 语义）。
  - Langfuse 路径拼接：去除尾部 `/` 后固定拼接 `/api/public/otel/v1/traces` 与 `/api/public/scores`。
- **热更新**：保存 `telemetry_settings` 时在同一事务内递增 `rules_revision` 并发送 `pg_notify('delens_rules', ...)`；各网关实例监听重载后原子切换外发器配置（配置非法或解密失败时记录中文告警日志并保留上次有效外发器，或安全退化为停止外发）。

---

## 3. 审计分层保留与分开 GC

### 3.1 分层判定与清理边界

- 保留层级沿用 [`audit.DeriveTier`](file:///home/raolejia/data/myprojects/delens/internal/audit/event.go#L83-L96)，写入前由审计管道统一推导并覆盖。
- 每次 GC 对三类目标分别以截止时间 `cutoff = now - days * 24h` 清理（仅当对应 `days > 0` 时执行）：
  1. `audit_events` 中 `retention_tier = 'short' AND created_at < cutoff_short`；
  2. `audit_events` 中 `retention_tier = 'long' AND created_at < cutoff_long`；
  3. `audit_event_payloads` 中 `created_at < cutoff_long`（跟随 `long` 保留期）。

### 3.2 分批清理与并发控制

- **分批删除 SQL**：依托既有索引 `audit_events_created_tier_idx (created_at, retention_tier)` 与 `audit_event_payloads_created_idx (created_at DESC)`，单批最多删除 `batch_size = 1000` 行，每批之间休眠 `50ms`，单次触发设置最大连续批数或执行超时上限（如 `500` 批或 `2m`），避免长事务锁表与复制延迟尖刺。
- **多实例互斥**：每轮 GC 开始前使用固定整数 key 调用 `SELECT pg_try_advisory_lock(...)`（使用专用 PG 连接或同一会话事务外显式锁并在 `defer` 中 `pg_advisory_unlock`）；未取得锁表示已有其他实例正在执行 GC，立即跳过并在状态中保持上次记录。
- **调度周期与优雅关闭**：
  - 后台调度器默认每 `15m` 执行一次检查（启动延迟短暂抖动后开始）；收到退出信号时可中断当前批次循环并在关闭期限内退出，不强行跑完剩余批次。
  - 提供独立运行状态表 `audit_gc_status`（单行 `id = 1`），持久化最近一轮执行时间戳、触发来源（`scheduled` / `manual`）、状态（`idle` / `running` / `succeeded` / `failed`）、各表删除行数、耗时及脱敏错误类型，供多实例环境下任意实例查询一致结果。

---

## 4. 外部采集过滤、信封结构与异步隔离

### 4.1 过滤规则

在 [`router.call.finish`](file:///home/raolejia/data/myprojects/delens/internal/router/router.go#L500-L549) 完成路由与响应组装后判断：
- 若外发模式为 `disabled`，不构建信封；
- 若 `export_scope == 'hit_only'`，仅当 `ev.RetentionTier == audit.TierLong` 时触发外发；
- 若 `export_scope == 'all'`，全部已完成请求均触发外发（含 `MISS_BYPASS`、`MISS_SAMPLED_UPSTREAM`、`MISS_FORWARD` 等）。

### 4.2 内存外发信封（`ExportEnvelope`）

`ExportEnvelope` 仅在内存中构造并传递，严禁写入 `audit_events` 或 `audit_event_payloads`：

| 字段 | 来源 | 说明 |
| --- | --- | --- |
| `Event` | `audit.Event` | 完整结构化审计事件（含 `TraceID`、`Protocol`、`RouteState`、`QuestionResults` 等） |
| `CallStart` / `CallEnd` | `router.call` | 网关整体处理起止时间 |
| `UpstreamCalled` | `c.called` | 是否实际发起了决策上游调用 |
| `UpstreamStart` / `UpstreamEnd` | `Upstream.Do` 前后 | 上游调用精确时间窗（未调用时为零值） |
| `CallerRequestBody` | `parsed.Raw` | 仅 `include_payloads=true` 时保留并截断；剥离 HTTP 请求头 |
| `CallerResponseBody` | `out.Response.Body` | 仅 `include_payloads=true` 时保留并截断；剥离 HTTP 响应头 |
| `UpstreamRequestBody` | `send.Raw` | 仅 `include_payloads=true && UpstreamCalled` 时保留（含注入题 + 转发原题） |
| `UpstreamResponseBody` | `resp.Body` | 仅 `include_payloads=true && UpstreamCalled` 时保留（上游原始判别结果） |
| `*Truncated` | 截断逻辑 | 记录各体字段是否超过 `max_payload_bytes` 被合法 UTF-8 截断 |

### 4.3 独立有界队列与背压指标

- **非阻塞入队**：外发器提供 `Emit(ExportEnvelope)`，入队采用 `select { case ch <- env: default: dropped.Add(1) }`，队列容量默认 `1024`，绝不阻塞主请求，也不占用本地 `audit.Writer` 队列。
- **批量与重试**：后台 Worker 按批次聚合发送 OTLP（默认批量 `50` 条或等待 `1s`），单次 HTTP 请求默认超时 `5s`，对网络错误 / `429` / `5xx` 最多指数退避重试 `2` 次（`4xx` 非 `429` 直接计失败不重试）。
- **原子指标**：进程内维护 `exported_total`、`export_failed_total`、`export_dropped_total`、`score_exported_total`、`score_failed_total`、`queue_depth` 以及最近脱敏错误类型与时间（错误日志与状态禁止打印 Endpoint 里的敏感 Query/Header 或载荷原文）。

---

## 5. 协议映射规范

### 5.1 TraceID 与 SpanID 规范化

- OTLP 规范要求 `traceId` 为 16 字节（32 位小写十六进制）、`spanId` 为 8 字节（16 位小写十六进制）。
- 若 `Event.TraceID` 本身已是合法 32 位十六进制字符串（如 [`trace.New()`](file:///home/raolejia/data/myprojects/delens/internal/trace/trace.go#L35-L43) 生成），转小写后直接作为 OTLP `traceId`。
- 若 `Event.TraceID` 为非 32 位 hex 的合法 `X-Request-Id`（如 `req-abc-1`），使用 `SHA-256(Event.TraceID)` 取前 16 字节转小写 hex 作为 OTLP `traceId`（保证同一 `trace_id` 确定性映射）；若为空则生成随机 16 字节 `traceId`。原始 `Event.TraceID` 始终保留在 `delens.trace_id` 属性中。
- 每次请求为根 Span 生成随机 8 字节 `rootSpanID`；若 `UpstreamCalled == true`，为上游子 Span 生成随机 8 字节 `upstreamSpanID`（`parentSpanId = rootSpanID`）。

### 5.2 通用 OTLP/HTTP（`mode == otlp`）

- 支持 `encoding == protobuf`（`Content-Type: application/x-protobuf`）与 `encoding == json`（`Content-Type: application/json`），统一启用 `Content-Encoding: gzip`（可配置或默认开启 gzip）。
- Resource 属性：`service.name = "delens-gateway"`。
- **当 `signal == traces`**（发送 `ExportTraceServiceRequest` 到 `/v1/traces`）：
  - **网关根 Span**（`name = "delens.decision.audit"`、`kind = SPAN_KIND_SERVER`、时间 `[CallStart, CallEnd]`）：
    - 基础属性：`delens.trace_id`、`delens.protocol`、`delens.route_state`、`delens.route_reason`、`delens.retention_tier`、`delens.fallback`、`delens.latency_ms`、`delens.api_key_id`、`delens.api_key_name`、`delens.matched_rule_ids`（string array）、`delens.matched_rule_patterns`（string array）、`delens.category_codes`（string array）、`delens.question_results`（JSON string）、`delens.caller_questions_forwarded/replaced/synthesized`。
    - 若 `include_payloads == true`：附加 `delens.caller.request`、`delens.caller.response` 及对应 `*_truncated` 布尔属性。
    - `status.code`：降级（`Fallback == true`）时标为 `STATUS_CODE_ERROR`（可附 `route_reason`），其余为 `STATUS_CODE_OK`。
  - **上游调用子 Span**（仅 `UpstreamCalled == true`，`name = "delens.upstream.decision"`、`kind = SPAN_KIND_CLIENT`、时间 `[UpstreamStart, UpstreamEnd]`、`parentSpanId = rootSpanID`）：
    - 属性：`gen_ai.request.model`（若非空）、`delens.upstream.model`、`delens.fallback`。
    - 若 `include_payloads == true`：附加 `delens.upstream.request`、`delens.upstream.response` 及对应 `*_truncated` 布尔属性。
- **当 `signal == logs`**（发送 `ExportLogsServiceRequest` 到 `/v1/logs`）：
  - 每条事件生成一条 `LogRecord`：
    - `timeUnixNano` / `observedTimeUnixNano` 取 `CallEnd`；
    - `traceId` / `spanId` 填入规范化标识；
    - `severityNumber` / `severityText`：`TierLong` 对应 `WARN`（其中降级为 `ERROR`），`TierShort` 对应 `INFO`；
    - `attributes` 写入上述全部 `delens.*` 结构化属性与 `gen_ai.request.model`；
    - `body` 为 JSON 字符串摘要（开启 `include_payloads` 时在结构化 JSON 中包含 `caller_request`、`caller_response`、`upstream_request`、`upstream_response`）。

### 5.3 Langfuse OTLP/HTTP Traces（`mode == langfuse`）

- 固定以 OTLP/HTTP 发送至 `<langfuse_base_url>/api/public/otel/v1/traces`（优先 `application/x-protobuf` + `gzip` 或 `application/json`，鉴权头 `Authorization: Basic base64(public_key + ":" + secret_key)` 与 `x-langfuse-ingestion-version: 4`）。
- **网关根 Span**（`kind = SPAN_KIND_SERVER`）：
  - `langfuse.observation.type`: `"span"`
  - `langfuse.trace.name`: `"delens:" + protocol + ":" + route_state`
  - `langfuse.user.id`: 若 `APIKeyName` 非空则为 `"key:" + APIKeyName`（或 `APIKeyID` 字符串）
  - `langfuse.trace.tags`: `["protocol:<p>", "route:<state>", "tier:<tier>", "triggered:<bool>"]`
  - `langfuse.trace.metadata.*`: 写入 `trace_id`、`protocol`、`route_state`、`route_reason`、`retention_tier`、`matched_rule_ids`、`matched_rule_patterns`、`category_codes`、`fallback`、`caller_questions_*`、`question_results`
  - `langfuse.trace.input`: 开启 `include_payloads` 时为包含原请求（含提示词）的 JSON 字符串；关闭时为仅含结构化审计元数据的脱敏摘要 JSON
  - `langfuse.trace.output`: 开启 `include_payloads` 时为包含 `route_state`、`question_results` 及最终响应的 JSON 字符串；关闭时为结构化判定摘要 JSON
- **上游调用子 Span**（仅 `UpstreamCalled == true`，`kind = SPAN_KIND_CLIENT`、`parentSpanId = rootSpanID`）：
  - `langfuse.observation.type`: `"generation"`
  - `gen_ai.request.model`: `UpstreamModel`（若非空）
  - `langfuse.observation.input`: 开启 `include_payloads` 时为注入自定义分类与原请求分类后的上游请求 JSON 字符串；关闭时为结构化计数摘要
  - `langfuse.observation.output`: 开启 `include_payloads` 时为上游返回的原始判别结果 JSON 字符串；关闭时为 `question_results` 摘要

### 5.4 Langfuse Score 补充上报（`langfuse_export_scores == true`）

- 当外发请求完成且 `len(QuestionResults) > 0` 时，在发出 OTLP Traces 请求之后，为每条 `QuestionResult` 异步调用 `POST <langfuse_base_url>/api/public/scores`（同一 Basic Auth），`observationId` 优先关联上游子 Span ID（未调用上游则关联根 Span ID）：
  1. **触发标志**（所有题型均上报）：
     - `name`: `"delens." + q.Code + ".triggered"`
     - `dataType`: `"BOOLEAN"`
     - `value`: `1`（`Triggered == true`）或 `0`
  2. **量化值**（按题型存在非 nil 字段时上报）：
     - `binary`（`q.Probability != nil`）：`name: "delens." + q.Code + ".probability"`、`dataType: "NUMERIC"`、`value: *q.Probability`
     - `ordinal`（`q.Level != nil`）：`name: "delens." + q.Code + ".level"`、`dataType: "NUMERIC"`、`value: *q.Level`
     - `categorical`（`q.OptionIndex != nil`）：`name: "delens." + q.Code + ".option_index"`、`dataType: "NUMERIC"`、`value: *q.OptionIndex`

> **待核查项（按 `AGENTS.md` 显式标记）**：Langfuse 云端及不同自托管版本的 OTLP 属性识别与 `/api/public/scores` 限流/批处理差异需按实际部署版本核查；阶段实施将以标准 OTLP Protobuf/HTTP 契约及 Langfuse 公开 API 文档测试为准，不承诺未抓包验证版本的专属渲染行为。

---

## 6. 管理端 API 与前端交互

### 6.1 API 契约（均需管理员权限 + 写接口 `X-DeLens-CSRF: 1`）

| 方法与路径 | 用途 |
| --- | --- |
| `GET /api/config/audit-settings` | 返回 `capture_triggered_payload`、`retention_long_days`、`retention_short_days` |
| `PUT /api/config/audit-settings` | 校验并更新上述三个字段，触发配置热更新 |
| `GET /api/audit-gc/status` | 返回最近 GC 状态与统计（来自 `audit_gc_status`） |
| `POST /api/audit-gc/run` | 手动触发立即执行一轮 GC（若已有实例持锁则返回正在运行提示或状态） |
| `GET /api/config/telemetry` | 返回当前外发配置（密钥/Header 值脱敏） |
| `PUT /api/config/telemetry` | 校验、加密凭证并热更新外发配置 |
| `POST /api/config/telemetry/test` | 使用草稿或已保存配置发送合成测试事件（OTLP 发一条测试 Span/Log；Langfuse 发测试 Trace，开启 Score 时同步验证 `/api/public/scores`），返回脱敏诊断结果，不写本地 `audit_events` |
| `GET /api/telemetry/status` | 返回本实例外发队列深度与累计发送/失败/丢弃统计 |

### 6.2 前端控制台交互

在审计管理页面（[`AuditView.vue`](file:///home/raolejia/data/myprojects/delens/web/src/views/AuditView.vue) 的审计设置抽屉/标签页或系统设置关联区域）提供：
1. **本地留存与分开 GC 卡片**：开关 `capture_triggered_payload`、`long` 保留天数（默认 180）、`short` 保留天数（默认 3，明确说明 `0` 为永不清理且 `audit_event_payloads` 跟随长期保留期）、“立即执行 GC”按钮与最近执行状态摘要。
2. **外部采集外发配置卡片**：`关闭` / `通用 OTLP (HTTP)` / `Langfuse` 单选切换；外发范围（仅命中 / 全部）与“外发请求/响应原文载荷”开关（带隐私提示）；对应协议表单（敏感字段留空不覆盖、支持显式清空）；“发送测试事件”按钮与实例外发指标（队列深度、成功、失败、丢弃数）。

---

## 7. 验收门禁

1. **分开 GC 验证**：集成测试验证 `short`（> 3 天）被清理而同期的 `long`（< 180 天）完整保留；`audit_event_payloads` 与 `long` 同步清理；`days = 0` 不触发对应清理；多实例并发调用 `RunOnce` 仅一个获取 PG Advisory Lock；`schemalint_test.go` 保持 `audit_events` 零原文约束通过。
2. **外发契约与隔离验证**：单元测试覆盖 `hit_only` vs `all`、`include_payloads` 开关、256 KiB UTF-8 截断、HTTP 鉴权头剥离、`traceId` 确定性规范化、OTLP/HTTP Protobuf 与 JSON 解码一致性、Langfuse OTLP + `/api/public/scores` 载荷结构；并发压测/慢接收端测试验证队列满载只丢弃计数且零阻塞主链路与本地 `audit_events` 写入。
3. **全量 CI 等价检查**：Go 侧 `gofmt -l .`、`go vet ./...`、`go test -race ./...` 及（有 PG 时）`go test -race -tags integration ./...`；前端 `pnpm run typecheck`、`pnpm test`、`pnpm run build`。
