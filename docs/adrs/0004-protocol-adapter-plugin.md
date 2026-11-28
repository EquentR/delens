# ADR-0004：协议适配插件化

- 状态：已接受
- 日期：2026-11-28

## 背景

DeLens 需要支持多个决策 API 协议（System One、Decisions、未来可能的其他标准）。如果每个协议的转换逻辑混入核心路由层，会导致耦合高、维护复杂、扩展困难。

## 决策

每个协议作为一个独立插件实现 `ProtocolAdapter` 接口：
- `Parse(raw request) → standard payload`
- `Validate(fixture) → error`
- `Compose(standard result) → protocol response`

核心路由层只与标准载荷和标准结果交互。插件自带 fixture 集合，负责验证"这个问题类型我认识"，不认识时告诉核心层"无法短路"。

第一版实现 System One 和 Decisions 两个插件。

## 后果

- 新增协议支持时只需实现新插件，不改核心。
- fixture 维护在各插件内，避免跨协议命名冲突。
- 协议差异（题数限制、答案顺序、类型名称）被隔离在插件内。
- 增加了项目模块数量，但换取了清晰的架构边界。

## 附录 A：接口细化（2026-11-28，TASK-06）

正文的 `Parse` / `Validate` / `Compose` 三方法过于粗略，无法承载 ADR-0002、ADR-0005、ADR-0007 的要求。本附录冻结第一版接口的职责划分；实现位于 `internal/domain`（纯类型）、`internal/adapter`（接口、注册表）与 `internal/adapter/adaptertest`（一致性测试套件）。接口冻结后才开始具体协议插件（TASK-07、TASK-08）；变更接口须按计划 §5.3 的回流表通知所有下游任务。

### A.1 分层与依赖

- `internal/domain`：协议、问题、标准载荷、标准层结果、路由状态与原因码；只含数据与极少数纯函数（命名空间辅助），**无任何外部依赖、不含校验**。
- `internal/adapter`：`ProtocolAdapter` 接口与注册表，仅依赖 `domain` 与 `fixture`。核心代码（路由、网关、注入）只通过该接口访问插件，**不 import 任何 `adapters/*`**。
- 档案（问题档案）属于 `risk` 配置对象，插件不得 import `risk`；插件通过 `adapter.SafeValues` 这一消费方小接口读取"已声明的安全值"，值以协议无关的 `domain.StandardValue` 表示。

### A.2 接口职责

| 方法 | 职责 |
| --- | --- |
| `Protocol()` / `Path()` / `Limits()` | 协议标识、入口路径（如 `/v1/systemone`）、请求体上限与总题数上限（System One 16、Decisions 400） |
| `SkipKeys()` | 载荷抽取需跳过的协议元数据键（交给 `extract.Options.SkipKeys`） |
| `Parse(body, traceID)` | 校验 trace id、体积、JSON；产出 `ParsedRequest`。**不支持的特性不是错误**：返回带 `Passthrough` 与原因码的请求，由路由原样转发（ADR-0007 第 6 条）；只有无法转发的情形返回 `*RejectError` |
| `Coverage(sourceType, min)` | 基于 `fixture.Coverage` 回答"该源类型是否有已验证的请求/响应 fixture" |
| `CanBypass(req, safe, min)` | 判断**每个**问题是否同时满足 ADR-0007 第 2 条三条件；返回是否可短路及不可短路的原因码。透传请求、未知类型、无安全响应 fixture、无已声明安全值一律为否 |
| `SafeResponse(req, safe)` | 生成协议安全响应，`usage` 为零值；`CanBypass` 为否时返回错误，**不得猜测安全值** |
| `Inject(req, specs)` | 把协议无关的 `QuestionSpec` 渲染为协议问题并追加到题序末尾，键/`name` 为 `__delens_<code>`；返回改写后的 `ParsedRequest`（`Raw` 为新请求体、注入题标记 `Injected`）；透传请求或超出题数上限时返回错误；请求的其余内容不变 |
| `ParseUpstream(req, body)` | 解析上游响应：调用方答案（按请求原序、原题号）与注入答案分离 |
| `ToStandard(req, q, answer)` | 把一个答案（通常是注入题答案）映射为 `StandardResult`，`req` 提供问题定义（选项、等级数）；答案格式异常返回 `ErrMalformedAnswer`（实现由 TASK-12 完成） |
| `Render(req, q, value)` | 把协议无关的 `StandardValue`（安全值、高风险值模板）渲染为目标协议答案；值与问题定义不符时返回错误 |
| `Assemble(req, upstreamBody, overrides)` | 组装返回给调用方的响应：剥离全部注入题答案，调用方答案的数量、顺序与键不变，按题序下标应用覆盖（只能覆盖调用方题） |
| `ErrorResponse(kind, detail)` | 协议风格的本地错误体（状态码、内容类型、体）；形状稳定、可测试 |

### A.3 几项决定

- **答案是不透明的**：`adapter.Answer` 仅携带题序下标、题号和该协议的原始 JSON，核心不理解其内部结构；理解它的只有插件。
- **题序下标是回填的主键**：Decisions 的 `name` 可缺省或为 `null`，所以覆盖与剥离以题序下标为准，题号用于展示与命名空间检查。
- **注入后的请求由 `Inject` 直接给出**：注入题的题号处于保留命名空间，改写后的请求体再经 `Parse` 会被当作"调用方占用保留前缀"而透传；所以 `Inject` 返回已带 `Injected` 标记的 `ParsedRequest`，供 `ParseUpstream`、`Assemble` 使用。\n- **注入命名空间**：调用方题号/`name` 以 `__delens_` 开头时，`Parse` 将请求标记为透传并给出 `UNSUPPORTED_FEATURE`。
- **路由不进入插件**：抽取截断、采样、降级聚合属于路由层；插件只回答与协议相关的问题（覆盖、安全响应、错误体）。

### A.4 一致性测试套件

`adaptertest.Check` 返回命名的失败列表，`adaptertest.Run` 把失败映射到 `testing.T`。套件对任意插件强制：超限请求体被拒、trace id 校验、未知类型不可短路、无档案不可短路、透传原因被保留且不注入、注入题在组装后被剥离且顺序与题号不变、调用方答案按原序返回、协议错误体形状稳定。套件以一个合规替身（`fakeadapter`）和若干故意违规的替身验证自身：每种违规必须被相应的检查项捕获。
