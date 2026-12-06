# ADR-0007：运行时路由、短路、注入与降级语义

- 状态：已接受
- 日期：2026-11-28

## 背景

规格 §2、§4.2 描述了四态路由、短路和降级，但留有几处无法直接实现的缺口：

- 规则未命中、未采样、某类型无 fixture 时"转发并记录未知类型"没有对应的路由状态；载荷抽取被截断、请求含不支持特性时的路由也未定义。
- 短路的"安全值"取决于问题语义：同样是 `noul`，问"是否违规"时安全值是 0，问"是否合规"时是 1。仅凭"类型有 fixture"生成安全响应，可能给出错误的安全结论。
- 自定义分类问题的注入范围、题数预算、命名空间、剥离规则，以及 Fail-Open / Fail-Close 对调用方具体返回什么，均未定义。
- 上游协议与调用协议的关系、凭证来源、本地拒绝与透传的边界未定义；已核实的资料对两个协议的错误体形状没有完整给出。

## 决策

### 1. 路由状态：增加第五态与原因码

路由状态扩充为五个：

- `HIT_UPSTREAM`、`MISS_SAMPLED_UPSTREAM`、`MISS_BYPASS`、`UPSTREAM_FALLBACK`（语义不变）。
- `MISS_FORWARD`：规则未命中、未采样，但因存在不可短路的原因而转发上游。

每个路由结果带一个**原因码**（审计字段 `route_reason`，可为空）：

| 原因码 | 含义 |
| --- | --- |
| `UNKNOWN_QUESTION_TYPE` | 含无已验证 fixture 的问题类型 |
| `SAFE_VALUE_UNDECLARED` | 类型有 fixture，但问题没有已声明的安全值（见第 2 条） |
| `EXTRACT_TRUNCATED` | 载荷抽取因深度或字节上限被截断，未扫描部分可能含风险 |
| `UNSUPPORTED_FEATURE` | 图片、`box`、multipart、流式、未核实的结构等不支持特性 |
| `UNPARSEABLE` | 请求无法被插件解析，但仍可原样转发 |
| `INJECTION_SKIPPED` | 某些启用分类因题数预算未能注入（见第 3 条） |
| `ALWAYS_INJECT` | 规则未命中且未采样，原本可短路，但存在适用的 `always_inject` 分类而必须转发上游注入审查（2026-12 修订） |

规则命中优先于一切：命中的请求始终是 `HIT_UPSTREAM`，原因码可附带 `EXTRACT_TRUNCATED` 等信息。**抽取被截断时禁止短路。**

### 2. 短路必须同时满足三个条件

仅当请求中的**每一个**问题都满足以下条件时才生成短路响应（`MISS_BYPASS`）：

1. 该协议该问题类型的 `request` 与 `response` fixture 均已验证，出处等级不低于 `fixtures.min_level`（ADR-0002 附录 A）。
2. 存在已验证的 `safe_response` fixture，定义该类型安全响应的结构。
3. 该问题命中一条**问题档案**（question profile）：档案由配置提供，按协议与题号/`name` 精确匹配（可附加类型约束），声明该问题的安全值。安全值以协议无关的标准层值表示（binary 的概率、categorical 的选中值、ordinal 的等级），由协议插件渲染为目标协议答案。

没有档案的问题一律转发（原因码 `SAFE_VALUE_UNDECLARED`）。这使"安全"的方向由部署方显式声明，而不是由 DeLens 猜测。

### 3. 注入规则

> **修订说明（2026-11-30 / 2026-12-01，见 ADR-0010 与 `docs/specs/custom-categories.md`）**：注入范围细化为“已启用且开启 `inject` 的分类（配置了回填目标时仅在请求含该目标题时注入）”；新增全局“替换映射模式”（允许在发往上游前移除被接管的调用方原题，返回时按原题序以高风险或安全值模板合成答案）；并新增分类级 `always_inject` 开关，允许在不命中规则且未采样的非透传请求上阻止短路并走 `MISS_FORWARD`（原因码 `ALWAYS_INJECT` 或原不可短路原因码）仅注入适用的 `always_inject` 分类。以下为默认“追加映射模式”的基础语义。

- **范围**：`HIT_UPSTREAM` 与 `MISS_SAMPLED_UPSTREAM` 都注入**所有启用分类**。盲测采样也注入，以便评估规则召回与分类结果。
- **位置与命名**：注入题追加在调用方题序末尾；System One 的题号、Decisions 的 `name` 使用 `__delens_<code>`。调用方题号/`name` 已使用 `__delens_` 前缀时，整个请求按 `UNSUPPORTED_FEATURE` 原样透传、不注入。
- **预算**：System One 总题数（含调用方自带题）不超过 16，Decisions 不超过 400。超出时按分类优先级截断，被跳过的分类记录原因码 `INJECTION_SKIPPED`，对应审计事件按长期保留。
- **剥离**：返回给调用方的响应必须去掉全部注入题的答案；调用方答案的数量、顺序和键保持不变。
- **请求不被改写**：除追加注入题外，不改动调用方的其他字段。

### 4. 降级语义

- 触发：上游超时、网络错误、可降级的状态码（5xx、429）、上游认证失败（401/403，属于 DeLens 自身凭证问题，同时告警）、响应超限或非 JSON、注入题答案缺失或无法映射。上游返回 4xx（调用方请求错误）时**原样回传**，不降级。
- 策略聚合：对本次请求注入的分类与命中规则关联的分类，只要有**一个**为 Fail-Close，整体 Fail-Close；否则 Fail-Open。没有关联分类时取全局默认（配置项 `DELENS_DEFAULT_DEGRADE_POLICY` / `default_degrade_policy`，默认 `open`）。
- 盲测采样（2026-12 补充）：全局采样率 `blind_sample_rate`（`[0,1]`，默认 `0`）持久化于 `gateway_settings`，通过 `delens_rules` 通知通道随不可变快照原子热更新；每次请求依据当前快照采样率判定是否进入 `MISS_SAMPLED_UPSTREAM`（仅当 `rate > 0` 且未命中规则时采样）。
- Fail-Open：返回协议安全响应（需第 2 条的全部条件）；条件不满足时返回协议风格的 5xx 错误。
- Fail-Close：返回协议风格的 5xx 错误。
- 单个注入分类的答案异常（缺失、格式不符、概率超出容差）只按**该分类**的策略处理：`open` 视为未触发，`close` 视为触发并采用高风险模板；不使整个请求降级。
- Decisions 的 `refusal`：注入题的 `refusal` 按该分类的策略处理；调用方题的 `refusal` 原样返回。

### 5. 上游约束（阶段一）

- 每个调用协议配置一个上游端点，上游协议与调用协议相同（透传加注入）。多端点、健康检查、轮询、重试属于阶段二。
- 上游凭证来自环境变量，不写入配置文件、日志或审计。
- 阶段一不做运行时协议桥接；跨协议转换只在标准层映射的单元测试层面验证。
- 上游 `Authorization` 由 DeLens 的凭证设置，调用方的认证头不转发。

### 6. 本地拒绝与透传

原则：**能转发就转发**，让上游返回原生错误，避免 DeLens 自造错误体。

- 本地拒绝仅限无法转发的情形：请求体超过上限、请求体不是 JSON 或无法读取。
- 结构无效、含不支持特性、类型未知的请求一律原样透传（原因码 `UNPARSEABLE`、`UNSUPPORTED_FEATURE`、`UNKNOWN_QUESTION_TYPE`），不注入、不短路。
- 本地错误体先采用官方文档/OpenAPI 的公开形状，fixture 标 `doc-derived`；两个协议的错误体格式仍属**待研究**（规格 §9），不对错误体的字节级兼容作承诺。

## 后果

- 规格 §2.5、§2.7、§4.2 同步更新五态与原因码；审计表 `route_state` 约束与 `route_reason` 列已按五态建立（迁移 `00001_audit_events.sql`）。
- 短路覆盖率取决于部署方声明的问题档案和已验证 fixture，上线初期短路比例会偏低；省费率不能按理论值承诺。
- 问题档案成为新的配置对象，需要在配置模型、导入工具与校验中落地；计划相应任务（TASK-11、TASK-13）需纳入。
- 路由引擎需区分更多原因码，审计和后续统计可以按原因拆分未短路的原因，指导补充 fixture 与档案。
- 阶段一不支持跨协议运行时桥接，上游必须与调用协议一致；这限制了部署形态，但避免在缺少 fixture 的情况下承诺转换兼容。

## 附录 A：阶段一上游客户端的实现约束与待研究项（TASK-15，I-08）

实现位于 `internal/upstream`。以下均为**实现选择**，不是对上游行为的承诺。

- **端点与多账号池（P1-5 修订）**：同一协议下支持配置多个上游账号（数据库 `upstream_accounts` 表，各协议独立分池，严禁跨协议路由或转换）。每个账号包含地址 `base_url`、加密凭证、可选模型改写 `model`（空串表示透传调用方 `model`，非空则在转发前替换 JSON 顶层 `"model"` 并记入审计 `upstream_model`）、优先级 `priority`（数值越大越优先）、权重 `weight`（1–1000）、启用状态 `enabled` 与可选账号级超时 `timeout_ms`（0 表示回落全局 `DELENS_UPSTREAM_TIMEOUT`）。所有保存、连接测试与转发地址均经 `upstream.EndpointURL` 规范化（路径未以协议段结尾时自动补齐 `/<protocol>`，已含协议段幂等不动；地址不得内嵌用户名密码）。仅已启用且凭证非空的账号进入活跃调度池。（2026-12 P1-5 修订：移除 `DELENS_UPSTREAM_SYSTEMONE_URL`、`DELENS_UPSTREAM_DECISIONS_URL`、`DELENS_UPSTREAM_SYSTEMONE_API_KEY`、`DELENS_UPSTREAM_DECISIONS_API_KEY` 等单端点环境变量及 YAML 覆盖项。）
- **凭证**：统一通过数据库 `upstream_accounts` 加密存储（`DELENS_APP_KEY` AES-256-GCM），不进入 `config.Config`；`Secret` 类型在格式化、日志与 JSON 中一律脱敏。以 `Authorization: Bearer <key>` 发送——认证方案**待研究**。
- **调度、被动熔断与故障转移（P1-5 新增）**：
  - 同协议活跃池内先按 `priority` 降序取最高优先级可用层，层内采用平滑加权轮询（Smooth Weighted Round-Robin）。
  - 仅使用**被动熔断**（不发送后台定时健康探测，避免额外 token/请求开销）：连续可重试失败达阈值（默认 3 次）打开熔断（默认冷却 30s）；收到 `429`（`status_429`）立即按响应 `Retry-After` 头（缺省 15s，钳制 `[1s, 5m]`）进入冷却；收到 `401/403`（`auth`）立即打开熔断（默认冷却 60s）。冷却到期后对单个探测请求进入半开（`Half-Open`，仅放行 1 个并发探测），成功则关闭熔断，失败则重新打开。
  - 单次请求内遇到可重试失败（`timeout`、`network`、`status_5xx`、`status_429`、`auth`、`oversize`、`not_json`、`unexpected_status`）自动故障转移到下一健康端点（单次请求不重选已失败端点，默认最多尝试不超过池容量且 ≤4 个端点）；全部端点均打开（`circuit_open`）或全部失败后按聚合策略触发 `UPSTREAM_FALLBACK`。非鉴权/非限流 4xx（`status_4xx`）与调用方取消（`canceled`）既不触发熔断也不故障转移，直接按既有语义处理。
- **请求头**：只转发调用方的 `Content-Type`、`Accept`（缺省 `application/json`），设置上游 `Authorization`，传递 `X-Request-Id`；调用方的 `Authorization`、`Cookie`、逐跳头一律丢弃。不跟随重定向。
- **响应头**：只回传 `Content-Type`、`Retry-After`、`X-Ratelimit-*`。
- **默认值**：全局超时 `DELENS_UPSTREAM_TIMEOUT`（30s）、响应体上限 `DELENS_UPSTREAM_MAX_RESPONSE_BYTES`（4 MiB，对解压后字节生效）。两者均未经上游核实，不据此对外承诺性能或兼容性。
- **错误分类**：`timeout`、`network`、`status_5xx`、`status_429`、`auth`（401/403）、`oversize`、`not_json`、`unexpected_status`（1xx/3xx）、`not_configured`、`circuit_open`（同协议池内全部活跃账号均处于熔断冷却期）均可降级；`status_4xx` 响应原样回传、不降级；`canceled`（调用方取消）不降级。上游 4xx 的体同样受响应体上限约束，超限按 `oversize` 处理。
- **日志与错误**：只记录协议、trace id、分类、状态码、耗时；不含请求体、响应体、上游地址与凭证。
- **待研究（I-08）**：上游的认证方案、限流（含 `Retry-After` 语义与配额头）、错误体格式的通用标准尚未核实；超时与响应上限的合理取值需按部署的上游版本核查。主动健康检查探针仍不在当前范围。
