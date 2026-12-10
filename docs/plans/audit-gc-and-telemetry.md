# 审计日志分层 GC 与外部采集外发实施计划

- 日期：2026-12-09
- 状态：待实施
- 设计依据：[ADR-0012](../adrs/0012-audit-tiered-gc-and-telemetry-export.md)、[规格：audit-gc-and-telemetry.md](../specs/audit-gc-and-telemetry.md)

## 交付目标

为 DeLens 补齐两项生产审计运维能力，且严格保持现有“主链路零阻塞”与“本地 `audit_events` 零原文（G4）”红线：
1. **分层分开 GC**：支持通过管理端与 API 热配置 `long`（默认 180 天）与 `short`（默认 3 天）保留天数（`0` 为禁用自动清理）；后台周期调度配合 PostgreSQL Advisory Lock 分批清理过期 `audit_events` 与 `audit_event_payloads`，支持手动立即执行与状态查询。
2. **外部审计采集外发**：支持在管理端单目标切换 `disabled` / `otlp`（OTLP/HTTP Protobuf 或 JSON，可选 `traces` / `logs`，自定义 Headers）/ `langfuse`（OTLP/HTTP Traces + 可选 `/api/public/scores`），支持“仅命中（`TierLong`）”或“全部”外发策略、可控原文载荷（剥离鉴权头 + 256 KiB UTF-8 截断）、连通性测试与运行时队列指标展示。

---

## 任务与依赖

| 编号 | 交付 | 前置 |
| --- | --- | --- |
| AGT-01 | 数据库迁移、Store 仓储与凭证加解密 | — |
| AGT-02 | 分层 GC 执行器与后台周期调度器 | AGT-01 |
| AGT-03 | OTLP/HTTP 与 Langfuse 外发编码器、队列与动态管理器 | AGT-01 |
| AGT-04 | Router 信封装配与 Server 热更新/优雅关闭集成 | AGT-02、AGT-03 |
| AGT-05 | 管理控制台 API 与前端设置/状态交互 | AGT-02、AGT-03、AGT-04 |
| AGT-06 | 全量回归验证与文档收口 | AGT-05 |

AGT-02 与 AGT-03 仅依赖 AGT-01 的数据结构与仓储接口，可并行推进。

---

## Task AGT-01 — 数据库迁移、Store 仓储与凭证加解密

- 状态：已完成（2026-12-10；迁移 `00020_audit_gc_and_telemetry.sql`、`SettingsStore`/`AuditGCStore`/`TelemetryStore` 及单测/PG 集成测试已全部跑通）

新增迁移脚本（紧接现有最新迁移 `00019_full_replace_mode.sql`）：
1. 扩展 `gateway_settings`：`retention_long_days INTEGER NOT NULL DEFAULT 180`、`retention_short_days INTEGER NOT NULL DEFAULT 3`（加范围 CHECK `0..3650`）。
2. 新增 `audit_gc_status` 单行表（`id = 1`）：记录最近一次 GC 的 `last_run_at`、`last_trigger`、`last_status`、`last_deleted_long`、`last_deleted_short`、`last_deleted_payloads`、`last_duration_ms`、`last_error_type`。
3. 新增 `telemetry_settings` 单行表（`id = 1`）：存储外发目标模式、过滤范围、原文开关、载荷上限、OTLP/Langfuse 端点、密文列（`otlp_headers_ciphertext`、`langfuse_secret_ciphertext`）、`key_version`、`version` 与 `updated_at`。

在 `internal/store` 实现：
- 扩展 `SettingsStore`：读写 `AuditSettings`（含 `CaptureTriggeredPayload`、`RetentionLongDays`、`RetentionShortDays`），沿用 `updateSetting` 事务与 `delens_rules` 通知。
- 新增 `TelemetryStore`：基于 `secrets.Cipher`（独立 AAD `delens/telemetry/v<version>`）加解密自定义 Headers JSON 与 Langfuse `secret_key`；实现 URL 协议校验（仅 `http`/`https`）、脱敏读取视图（不返回明文密钥）与局部留空/显式清除逻辑，保存时同事务递增 `rules_revision` 并发出 `delens_rules` 通知。
- 新增 `AuditGCStore`：基于 `(created_at, retention_tier)` 分批删除 `short`/`long` 及 `audit_event_payloads`（使用 `pg_try_advisory_lock` 防多实例并发），并读写 `audit_gc_status`。

**验收**
- `internal/store/schemalint_test.go` 保持通过（`audit_events` 无任何自由文本列）。
- 集成测试覆盖：新迁移可正反向执行；`AuditGCStore` 准确删除过期 `short` 与 `audit_event_payloads` 而保留未过期 `long`；`days = 0` 不触发清理；`TelemetryStore` 加密往返、错误 AAD 拒绝、留空不覆盖旧密文、显式清空生效。

---

## Task AGT-02 — 分层 GC 执行器与后台周期调度器

- 状态：已完成（2026-12-10；`internal/auditgc` 周期调度、手动触发、并发防重、优雅退出及 PG 多实例集成测试已全部跑通）

在 `internal/audit`（或独立包 `internal/auditgc`）实现 GC 运行器：
- 周期性（默认 `15m`，带启动抖动）读取当前保留天数与上次状态，按批（默认 `batchSize = 1000`，批间间隔 `50ms`，单轮超时上限）执行清理并回写 `audit_gc_status`。
- 暴露 `RunOnce(ctx, trigger)` 供手动立即执行接口复用；若未获取 PG Advisory Lock，直接返回“已有实例正在执行”状态而不报错覆盖。
- 支持 `context.Context` 取消并在服务关闭时快速退出等待中的批次。

**验收**
- 单元测试（基于假 Store/Clock）覆盖正常清理、周期调度、`context` 取消立即退出与锁冲突跳过路径。
- 集成测试验证两并发 Goroutine/实例同时触发仅一个真正执行删除并更新 `audit_gc_status`。

---

## Task AGT-03 — OTLP/HTTP 与 Langfuse 外发编码器、队列与动态管理器

- 状态：已完成（2026-12-10；`internal/telemetry` 的 OTLP/HTTP Traces/Logs Protobuf+JSON 编码、Langfuse + Scores、256 KiB UTF-8 截断、独立有界异步队列与连通性测试已全部跑通）

新增 `internal/telemetry` 包（评估引入 `go.opentelemetry.io/proto/otlp` 或使用标准 Protobuf/JSON 结构，优先保持依赖最小化与类型安全）：
1. **外发信封与截断**：定义 `Envelope`、合法 UTF-8 字节截断工具（默认 `256 KiB`），并显式校验不承载 HTTP `Authorization` 等请求/响应头。
2. **TraceID 规范化**：32 位 hex 直接复用，其余合法 `trace_id` 用 SHA-256 前 16 字节转 hex 确定性映射，空值生成随机 16 字节。
3. **编码器**：
   - OTLP/HTTP `Traces`（父 Span `delens.decision.audit` + 条件子 Span `delens.upstream.decision`）与 `Logs`（结构化 `LogRecord`），支持 `protobuf` 与 `json` + `gzip`。
   - Langfuse OTLP/HTTP `Traces`（`langfuse.*` 与 `gen_ai.request.model` 映射、Basic Auth + `x-langfuse-ingestion-version: 4`）与可选异步 `POST /api/public/scores`（按 `QuestionResults` 生成 `BOOLEAN` 触发分 + `NUMERIC` 概率/等级/选项分）。
4. **异步有界队列与 `DynamicExporter`**：
   - 独立有界队列（默认容量 `1024`）+ 批量聚合（默认 `50` 条 / `1s`）+ 短超时 `5s` + 有限重试（`429`/网络/`5xx` 退避重试，其余 `4xx` 不重试）；
   - 原子指标：`exported_total`、`export_failed_total`、`export_dropped_total`、`score_exported_total`、`score_failed_total`、`queue_depth`、`last_error_type`、`last_error_at`；
   - `DynamicExporter` 支持原子切换有效配置（配置加载/解密失败时保留旧实例并记录中文告警，类似 `upstream.Dynamic`）；
   - 提供 `TestConnection(ctx, cfg)` 同步发送合成测试事件，返回脱敏诊断（状态码、耗时、错误分类）。

**验收**
- 单元测试覆盖 `hit_only` / `all` 过滤、`include_payloads` 开关、256 KiB UTF-8 截断、`traceId` 确定性映射、OTLP Protobuf/JSON 反序列化验证、Langfuse Span + Score 载荷黄金校验。
- 并发/阻塞测试验证慢接收端（如阻塞 10s）下 `Emit` 耗时始终亚毫秒且队列满时准确计数 `export_dropped_total`。

---

## Task AGT-04 — Router 信封装配与 Server 热更新/优雅关闭集成

- 状态：已完成（2026-12-10；`internal/router`、`internal/gateway`、`cmd/server/main.go` 集成与单测/网关端到端测试已全部跑通）

1. 扩展 `internal/router`：
   - 在 `call.callUpstream` 记录 `upstreamStart` / `upstreamEnd` 时间窗，保留注入后发送体 `send.Raw` 与上游原始响应体 `resp.Body` 的只读引用；
   - 仅当依赖注入了 `TelemetryExporter` 且满足外发启用及过滤条件（`all` 或 `TierLong`）时，在 `call.finish` 装配 `Envelope` 并调用非阻塞 `Emit`；未启用或未命中时零额外拷贝开销。
2. 扩展 `internal/gateway` 与 `cmd/server/main.go`：
   - 装配 `DynamicExporter` 与 `AuditGC` 后台任务；
   - 将 `TelemetryStore` 挂载到 `delens_rules` 监听/对账回调中实现多实例热更新；
   - `ShutdownTimeout` 阶段协调停止 GC、排空外发队列（超时则放弃剩余并发出告警），与本地 `audit.Writer` 互不阻塞。

**验收**
- 端到端网关测试（假上游 + 本地 `httptest` OTLP/Langfuse 接收器）：
  - `hit_only` 模式下 `MISS_BYPASS` 不外发、`HIT_UPSTREAM` 与分类 `Triggered` 与 `UPSTREAM_FALLBACK` 均外发；
  - `all` 模式下全流量外发，短路请求不含上游子 Span，注入请求含父 Span（原请求+最终结果）与子 Span（注入后上游请求+上游判别结果）；
  - 热更新配置后新请求立即按新目标/模式外发。

---

## Task AGT-05 — 管理控制台 API 与前端设置/状态交互

- 状态：已完成（2026-12-10；`internal/adminapi` 接口与测试、`web/` API 封装、`AuditSettingsDrawer.vue`、`AuditView.vue` 及 Vitest/typecheck/build 已全部跑通）

1. `internal/adminapi`：
   - 扩展 `GET/PUT /api/config/audit-settings`（兼容旧字段，新增 `retention_long_days`、`retention_short_days`）；
   - 新增 `GET /api/audit-gc/status` 与 `POST /api/audit-gc/run`；
   - 新增 `GET/PUT /api/config/telemetry`、`POST /api/config/telemetry/test`、`GET /api/telemetry/status`（全部要求管理员会话 + 写操作 CSRF）。
2. `web/`：
   - 更新 `web/src/api/audit.ts`（或配置 API 模块）与 [`AuditView.vue`](file:///home/raolejia/data/myprojects/delens/web/src/views/AuditView.vue)（或拆分独立组件如 `AuditSettingsDrawer.vue`），呈现：
     - 保留期与分开 GC 配置、最近清理统计与“立即执行 GC”按钮；
     - 外部采集目标切换（禁用 / OTLP / Langfuse）、外发范围、原文载荷开关（带隐私警示）、密钥只写留空/清空交互、“发送测试事件”按钮与实时队列统计卡片。

**验收**
- 后端 `adminapi` 测试覆盖权限控制（非管理员 403、缺 CSRF 403）、参数校验、密钥脱敏不回传、草稿测试接口。
- 前端 Vitest 单测覆盖表单校验、保留天数设置、密钥留空/显式清除、测试按钮反馈与 GC 状态渲染。

---

## Task AGT-06 — 全量回归验证与文档收口

- 状态：已完成（2026-12-10；已跑通 Go `gofmt`/`go vet`/`go test -race`/`go test -race -tags integration` 及前端 `typecheck`/`test`/`build`）

- 按 `AGENTS.md` 执行完整检查门禁：
  - `gofmt -l .`
  - `go vet ./...`
  - `go test -race ./...`
  - `go test -race -tags integration ./...`（配合 `DELENS_TEST_DATABASE_URL`）
  - `web/` 下 `pnpm run typecheck`、`pnpm test`、`pnpm run build`
- 回填本计划任务状态与实测结果，确认未核查的外部服务端行为已如实标注。
