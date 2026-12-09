# DeLens 自定义分类与映射规格

- 状态：已实现（2026-11-30）；完全替换映射模式（§4.4）于 2026-12-08 增补
- 日期：2026-11-30
- 关联决策：`docs/adrs/0005-universal-risk-standard-layer.md`、`docs/adrs/0007-routing-bypass-injection-fallback.md`、`docs/adrs/0008-phase1-config-import-cli.md`、`docs/adrs/0009-management-api-gui-config-write.md`、`docs/adrs/0010-category-injection-modes-and-optional-backfill.md`、`docs/adrs/0011-full-replace-injection-mode.md`
- 领域词汇：`CONTEXT.md`

---

## 1. 目标、范围与非目标

本规格定义 DeLens「自定义分类」模块的完整领域语义、运行时注入/替换/回填契约、存储与热更新模型、管理 API 及管理控制台 UI 交互标准。

### 1.1 本阶段范围

- **分类标识自动生成**：新建分类时自动生成合法 `code`，允许在高级选项中手动改写。
- **分类职责解耦**：新增显式 `inject`（参与上游注入）开关，并将 `backfill`（显式回填映射）调整为可选，支持“仅规则归类 / 仅审计观测 / 映射回填”三种角色。
- **全局注入模式**：新增全局热更新配置 `injection_mode`，支持在管理端切换 **`append`（追加映射模式）**、**`replace`（替换映射模式）** 与 **`full_replace`（完全替换映射模式，ADR-0011）**，并可视化管理当前参与注入的分类集合。
- **按请求过滤无关分类**：绑定了回填目标 `target.id` 的分类仅在调用方原请求包含该题且该题标准类型与 `effectiveTargetKind = target.kind || cat.kind` 一致时发往决策上游。
- **同类与跨类型多对一回填（P3-13）**：支持任意 `binary` / `categorical` / `ordinal` 源分类映射到任意标准类型的调用方目标题（3×3 组合），并支持多条同源或异源自定义分类映射到同一个调用方目标题，按分类优先级降序仲裁。
- **调用方目标题观测缓存（自动去重）**：决策请求经过网关时，异步去重记录调用方请求中的目标题结构元数据（不含任何原文），供管理端配置回填目标与问题档案时快速下拉绑定。
- **管理端动态表单**：将二元 / 选项 / 等级的配置与回填表单升级为动态增删联动表单，附带清晰的功能区别说明与正确示例。

- **策略组级注入与采样覆盖（P1-7）**：支持通过 `/api/policy-groups` 创建可复用的策略组，并在 `api_keys` 上可选绑定；策略组可覆盖 `injection_mode`（`append`/`replace`/`full_replace`）、生效注入分类子集（`category_codes` 为 `null` 时继承全局启用分类，非空或空数组 `[]` 时仅从该集合选取已启用且开启 `inject` 的分类）与 `blind_sample_rate`（规则匹配器与 `question_profiles` 仍保持全局）。

### 1.2 非目标与后续演进（明确排除在本阶段外）

- **一对多回填**：单条自定义分类同时覆盖调用方多个目标题。
- **单分类多分支值映射**：同一多选题/等级题的不同选项或不同等级各自映射到不同目标值（本阶段为标准两态跨类型回填：触发写 `high_risk`，未触发写 `safe`）。
- **跨协议运行时桥接与等级缩放**：沿用 ADR-0005 / ADR-0007 既有边界。

---

## 2. 概念模型与字段语义

### 2.1 全局注入配置（`InjectionSettings`）

| 字段 | 类型 | 取值与默认值 | 说明 |
| --- | --- | --- | --- |
| `injection_mode` | `string` | `append`（默认） / `replace` / `full_replace` | 全局自定义分类映射模式。随不可变配置快照原子热更新，单次请求内保持一致。 |

### 2.2 自定义分类（`risk.Category`）

| 字段 | 类型 | 是否发往决策上游 | 语义说明 |
| --- | --- | --- | --- |
| `code` | `string` | 仅作题号/`name` 标识（加前缀 `__delens_<code>`） | 不可变主键，匹配 `^[a-z][a-z0-9_]{1,62}$`。用于规则引用、审计标识、API 路径、JSON 导入合并及上游题号匹配，**不作为语义判别指令**。 |
| `name` | `string` | **不发往上游** | 人类可读的显示名称（如“欺诈风险”），用于管理端列表、选择器与告警提示。 |
| `criteria` | `string` | **发往上游**（`instructions`） | 面向决策上游的自然语言风险判别标准（例如“判断内容是否包含诱导转账行为”）。仅作规则归类（`inject = false`）时允许留空。 |
| `enabled` | `bool` | 控制是否生效 | 总开关。停用（`false`）的分类不参与上游注入（规则仍可保留引用历史）。 |
| `inject` | `bool` | 控制是否参与上游审查 | 显式注入开关。`false` 表示该分类仅用于规则归类、审计分组与降级聚合，**绝不发往决策上游**；`true` 且 `enabled = true` 时才进入上游注入候选集。 |
| `always_inject` | `bool` | 控制未命中规则时是否始终注入 | 显式强制注入开关（默认 `false`，须在 `inject = true` 时才允许为 `true`）。开启后，即使请求未命中任何规则且未命中盲测采样，只要该分类对当前非透传请求适用（无回填目标，或原请求含 `backfill.target.id` 且标准题型与生效目标类型匹配），也会阻止 `MISS_BYPASS` 短路并通过 `MISS_FORWARD` 发往上游注入此分类。 |
| `priority` | `int` | 决定题序与仲裁顺序 | 数值越大越优先；同优先级按 `code` 升序。同时决定题数预算截断顺序与多对一回填胜出顺序。 |
| `degrade` | `string` | 不发往上游 | 降级策略：`open`（Fail-Open）或 `close`（Fail-Close）。 |
| `kind` | `string` | 决定上游原生题型 | 标准问题类型：`binary`、`categorical`、`ordinal`。 |
| `question` | `object` | **发往上游** | 协议中立的问题定义：`binary` 为 `{}`；`categorical` 含 `options: [{value, description?}]`；`ordinal` 含 `levels: [{label, description?}]`（从低到高，2–10 级）。 |
| `overrides` | `map` | **发往上游**（按协议生效） | 可选的逐协议指令/文案覆盖（`systemone` / `decisions`），覆盖后选项集合与等级数必须与 `question` 一致。 |
| `backfill` | `object \| null` | **不发往上游** | 可选的显式回填映射。为 `null` 时不改写调用方响应；非空时含 `trigger`（按源分类类型）、`target: {id, kind?}`（`kind` 省略时默认沿用分类 `kind`）、`high_risk`、`safe`（按目标题类型）。 |

### 2.3 三种标准问题类型对照

| 标准类型 `kind` | System One 题型 | Decisions 题型 | 上游返回特征 | 适用场景 |
| --- | --- | --- | --- | --- |
| `binary` | `noul` | `predicate` | 输出 `0~1` 风险概率 | 单一“是/否”风险判别（如是否涉诈、是否含违禁内容） |
| `categorical` | `choice` | `choice` | 单选一个选项并输出各选项概率分布 | 多选一离散风险归类（如正常 / 引流 / 欺诈 / 辱骂） |
| `ordinal` | `score` | `score` | `2~10` 个有序等级（索引从 0 起），输出概率分布与加权分 | 需区分严重程度分级的评估（如无 / 轻微 / 中等 / 严重） |

---

## 3. 自定义分类的三种业务角色

通过组合 `enabled`、`inject` 与 `backfill`，每条分类在系统内具有唯一且无歧义的角色：

| 角色 | 条件 | 是否发往决策上游 | 是否改写调用方响应 | 参与规则关联与降级聚合 | 审计 `question_results` |
| --- | --- | --- | --- | --- | --- |
| **仅规则归类** | `inject = false`（无论 `enabled`） | 否 | 否 | 是（通过规则 `category_code`） | 不产生注入题结果 |
| **仅审计观测** | `enabled = true` 且 `inject = true` 且 `backfill = nil` | 是（始终以追加方式注入） | 否（不触发回填，不触发替换） | 是 | 记录判定值；`triggered` 恒为 `false`；异常时 `degraded = true` |
| **映射回填** | `enabled = true` 且 `inject = true` 且 `backfill != nil` | 仅当原请求包含 `backfill.target.id` 且标准题型匹配时纳入候选 | 是（按全局 `injection_mode` 追加覆盖或替换合成） | 是 | 记录判定值、`triggered`、`degraded` |

> 注：若 `enabled = false` 且 `inject = true`，分类视为已停用，不参与注入（保留 `inject = true` 便于后续一键重新启用）。

---

## 4. 运行时注入、替换与回填契约

注入流程在以下非透传（`req.Passthrough == false`）路由分支执行：
- **`HIT_UPSTREAM` 与 `MISS_SAMPLED_UPSTREAM`**：从 `snap.Categories().Injectable()`（`enabled && inject`）选取候选分类（全量注入）。
- **`MISS_FORWARD`（且存在适用的 `always_inject` 分类）**：仅从 `snap.Categories().AlwaysInjectable()`（`enabled && inject && always_inject`）选取候选分类（按 `backfill.target.id` 过滤）。若原本满足 `MISS_BYPASS` 短路条件，因存在适用 `always_inject` 分类而阻止短路并转为 `MISS_FORWARD`，原因码记为 `ALWAYS_INJECT`；若原本已因其他不可短路原因（如 `EXTRACT_TRUNCATED`、`SAFE_VALUE_UNDECLARED`）进入 `MISS_FORWARD`，保留原原因码并一并注入适用的 `always_inject` 分类。
- **`MISS_BYPASS` 及所有透传请求**：不执行注入与替换。

### 4.1 候选分类筛选与按请求过滤

设 `original` 为调用方原始解析请求，`snap` 为本次请求持有的不可变快照：

1. **基础筛选**：从 `snap.Categories()` 取全部满足 `cat.Enabled && cat.Inject` 的分类（已按 `priority` 降序、同优先级 `code` 升序排列）；若请求所属调用方 API Key 绑定了设置了非空或空数组 `category_codes` 覆盖的策略组，则仅保留 `code` 位于该子集内的候选分类（`category_codes == null` 时继承全局启用分类）。
2. **注入模式与采样解析**：若该策略组显式配置了 `injection_mode` / `blind_sample_rate`，优先使用策略组取值，否则回落到全局配置。
3. **按请求目标题与目标题型过滤**：
   - 若 `cat.Backfill == nil`（仅审计观测）：纳入本次请求候选集 `candidates`。
   - 若 `cat.Backfill != nil`（映射回填）：令 `targetKind = cat.Backfill.Target.Kind`（为空时取 `cat.Kind`），检查 `original.CallerQuestions()` 中是否存在 `q.ID == cat.Backfill.Target.ID` 且 `q.Kind == targetKind`：
     - **存在且标准题型匹配**：纳入 `candidates`（`always_inject` 适用性检查采用相同条件）；
     - **不存在，或存在同名题但标准题型不匹配**：本次请求静默跳过该分类，**不发往上游，也不记入 `Skipped` / `INJECTION_SKIPPED`**（属于与当前请求无关或不匹配的分类，不浪费题数预算）。

### 4.2 全局「追加映射模式（`append`）」

1. **预算截断**：
   - 可用预算 `budget = ad.Limits().MaxQuestions - len(original.Questions)`。
   - 按 `candidates` 优先级顺序选取前 `min(len(candidates), budget)` 条纳入 `toInject`，超出预算的记入 `Skipped`（路由原因码 `INJECTION_SKIPPED`，审计按长期保留）。
2. **发往上游**：
   - 保留调用方全部原题，将 `toInject` 渲染为 `__delens_<code>` 追加在题序末尾。
3. **解析与多对一回填**：
   - 剥离全部注入题答案，调用方原题答案默认原样保留。
   - 按 `toInject` 优先级顺序逐条评估：
     - 若 `cat.Backfill == nil`：映射标准层并生成审计摘要（`triggered = false`），不产生覆盖；若该注入题答案缺失/异常/`refusal`，标记 `degraded = true`。
     - 若 `cat.Backfill != nil`：评估触发条件（单题异常/`refusal` 时：`open` 视为未触发、`close` 视为触发，均标记 `degraded = true`）。
     - 若触发：按 `targetKind`（`target.kind || cat.kind`）使用 `cat.Backfill.HighRisk` 渲染目标题答案；多条分类（可为不同源类型）触发并指向同一个 `target.id` 时，**优先级较高者胜出**（先写入 `overrides[targetIndex]`，后来者不得覆盖）。若渲染失败（例如目标选项值拼写不在调用方选项内或等级越界），保留审计 `triggered = true`，不覆盖原答案，并输出脱敏的结构化告警日志（仅记录 `category_code`、`target_id`、`target_kind` 等元数据，不含原文与选项文本）。

### 4.3 全局「替换映射模式（`replace`）」

替换模式的目标是用自定义分类**完全接管**原请求中被映射的调用方目标题，以节省题数预算并替换旧判定标准，同时对未接管的其他调用方原题保持透明透传。

#### 4.3.1 接管判定与防漏审预算分配

将 `candidates` 分为两组：
- **目标接管组**：`cat.Backfill != nil` 的候选分类，按 `target.id`（映射到原请求中的唯一非注入题 `targetQ`）分组；
- **纯审计观测组**：`cat.Backfill == nil` 的候选分类。

对每个存在候选分类的 `targetQ`（按组内最高优先级降序处理）：
1. **目标题型与试渲染前置检查**：若组内所有分类的 `targetKind == targetQ.Kind` 且每条分类的 `Safe` 与 `HighRisk` 均可成功针对 `targetQ` 渲染（`ad.Render(original, targetQ, val)` 无错），则该 `targetQ` 具备**可替换资格**；否则该 `targetQ` 退回保留原题，组内分类按追加方式参与预算（避免替换后因目标选项不存在或等级越界而无法合成合法响应）。
2. **原子接管与防漏审约束**：
   - 对具备可替换资格的 `targetQ`，若其对应的全部 `k` 条分类一起替换 `targetQ` 后的净题数变化为 `k - 1`。
   - 只有当当前剩余总题数预算**足以容纳该目标题对应的全部 `k` 条分类**时，才执行替换：将 `targetQ` 记入 `replacedTargets`，将这 `k` 条分类全部纳入 `toInject`。
   - **防漏审保护**：若剩余预算不足以同时容纳这 `k` 条分类，**不得移除 `targetQ`**（防止删掉调用方原题后又漏审部分子分类）；改为保留 `targetQ` 原题，按优先级尽量以追加方式塞入剩余预算，放不下的记入 `Skipped`（`INJECTION_SKIPPED`）。
3. **纯审计观测组**：在目标接管组分配完后（或与目标接管组统一按全局 `priority` 排序，遇到目标接管组时整组原子判断预算——具体实现保证高优先级分类先获得预算），对剩余预算按优先级纳入 `toInject`，放不下的记入 `Skipped`。
4. **保底不变量**：发往上游的最终请求题数必须满足 `1 <= len(upstreamReq.Questions) <= ad.Limits().MaxQuestions`。

#### 4.3.2 发往上游

- 协议插件构造上游请求体 `upstreamReq` 时：
  - **跳过** `replacedTargets` 中的调用方原题（System One 从 `questions` 对象移除对应 key；Decisions 从 `questions` 数组移除对应元素）；
  - 保留未替换的调用方原题（保持原序）；
  - 将 `toInject` 渲染为 `__delens_<code>` 追加在末尾。
- `upstreamReq.Raw` 的其余顶层字段与 `state`/`input` 保持原样不变。

#### 4.3.3 响应解析与合成拼回

1. 协议插件使用 `upstreamReq` 解析 `upstreamBody`，提取未替换调用方原题答案与注入题答案。
2. 对每个分类评估标准层结果、审计摘要与触发状态（单题异常按该分类 `degrade` 处理：`open` 视为未触发、`close` 视为触发，均标 `degraded = true`）。
3. 对每个在 `replacedTargets` 中的调用方原题 `targetQ`（下标 `origIdx`），**必须**生成一个合成答案写入 `overrides[origIdx]`：
   - 若接管该题的分类中有**至少一条触发**：取触发者中**优先级最高**那条分类的 `backfill.high_risk` 模板，经 `ad.Render(original, targetQ, highRiskVal)` 渲染；
   - 若接管该题的分类**全部未触发**：取接管该题且本次实际注入的分类中**优先级最高**那条分类的 `backfill.safe` 模板，经 `ad.Render(original, targetQ, safeVal)` 渲染；
   - 若上述渲染意外失败，整个 `Resolve` 返回错误，触发 `UPSTREAM_FALLBACK` 降级（绝不返回缺题的残缺响应给调用方）。
4. 协议插件按**调用方原始请求 `original.Questions` 的原始题序与键名**组装最终响应：
   - 剥离全部注入题答案；
   - 未替换原题使用上游真实答案（若被追加类分类覆盖则用覆盖值）；
   - 被替换原题使用 `overrides[origIdx]` 填回原下标/原键名位置；
   - 顶层 `model`、`usage` 等字段沿用上游响应原样透传。

### 4.4 全局「完全替换映射模式（`full_replace`）」

完全替换模式在替换模式的基础上，把未被分类接管、但问题档案允许合成的调用方原题也移出上游请求，使题数预算尽量留给注入题（ADR-0011）。

#### 4.4.1 每道调用方原题的答案来源

按以下顺序为 `original.CallerQuestions()` 中的每道题 `q` 确定答案来源：

1. **分类接管**：`q` 是某个候选分类的回填目标时，完全按 §4.3.1 判定（含试渲染与防漏审保护）。接管成功记入 `replacedTargets`；接管失败时 `q` **保留发往上游**（即使存在可合成的档案），其分类按追加方式参与预算。
2. **档案合成**：`q` 不是任何候选分类的回填目标，且 `snap` 中存在与 `q` 匹配（§2 问题档案匹配规则）的档案、该档案 `synthesize = true`、`ad.Render(original, q, profile.safe)` 成功时，`q` 记入 `synthesizedTargets`，不发往上游，渲染结果暂存在计划中。
3. **照常上送**：其余调用方题保留发往上游。

#### 4.4.2 预算与保底

- 预算起点为 `len(original.Questions) - len(synthesizedTargets)`，其后完全沿用 §4.3.1 的分组原子接管与按优先级追加逻辑。
- 最终 `toInject` 为空时，本次**不做任何改写**（不移除接管题，也不做档案合成），调用方原题全部照常上送；被预算跳过的分类仍记入 `Skipped`。由此保证 `1 <= len(upstreamReq.Questions) <= ad.Limits().MaxQuestions`。
- 未参与任何注入路径的请求（透传、短路、无 `always_inject` 的普通转发）不受注入模式影响。

#### 4.4.3 发往上游与合成拼回

- 发往上游：调用 `ad.Rewrite(original, specs, replacedTargets ∪ synthesizedTargets)`。
- 响应解析：`replacedTargets` 按 §4.3.3 合成；`synthesizedTargets` 直接使用计划中暂存的档案安全值答案写入 `overrides`；随后经 `ad.AssembleReplaced` 按原题序组装。
- 档案合成题不产生 `question_results` 条目（它们不是自定义分类结果）。

#### 4.4.4 问题档案的合成许可

- 问题档案新增布尔字段 `synthesize`（默认 `false`）。只有显式开启的档案参与档案合成；该字段不影响档案在短路与整体降级 Fail-Open 中的用途。
- 合成对所有注入路径生效（含 `HIT_UPSTREAM`），开启前须确认该题在命中规则的请求中被直接答为安全值是可接受的。

### 4.5 降级与审计契约

- **策略聚合**（沿用 ADR-0007 第 4 条）：对“本次实际注入的分类 ∪ 命中规则关联的分类”，任一为 `close` 则整次上游失败按 Fail-Close 返回协议风格 5xx；否则有已知分类按 Fail-Open。
- **Fail-Open 边界**：即使全局处于 `replace` 或 `full_replace` 模式，整次上游失败（`UPSTREAM_FALLBACK`）执行 Fail-Open 时，安全响应仍基于调用方**原始请求 `original`** 与问题档案（`question_profiles`）生成，不依赖任何注入结果。
- **审计事件**：
  - `matched_rule_patterns`：快照记录命中规则的具体词/正则（来自管理员配置，非请求原文），避免规则后续修改或删除后审计不可读。
  - `category_codes`：记录命中规则关联的分类 `code` 与本次实际注入的分类 `code`（与现有口径保持一致）。
  - `question_results`：记录每条实际注入分类的摘要（`code`、`kind`、`source_type`、`probability`/`probabilities`/`option_index`/`level`、`triggered`、`degraded`），**严禁包含任何请求原文或指令原文**。
  - 答案来源计数：`caller_questions_forwarded`（发往上游的调用方原题数）、`caller_questions_replaced`（被分类接管合成的题数）、`caller_questions_synthesized`（按问题档案合成的题数），均为非负整数，未调用上游时均为 0；仅记数量，不记题号。
  - 保留层级（`audit.DeriveTier`）：沿用现有规则（命中规则、任一 `triggered`、任一 `degraded`、降级或 `INJECTION_SKIPPED` 均为 `long`；其余为 `short`）。
  - **触发阈值时的完整请求留存（默认关闭）**：全局热更新开关 `capture_triggered_payload`（默认 `false`）。仅当显式开启且本次请求存在至少一条分类触发高风险阈值（`triggered = true`）时，才通过有界异步队列将原始请求体（上限 64 KiB，超出截断）写入独立子表 `audit_event_payloads`，不污染 `audit_events` 主表，并仅对管理员开放按 `trace_id` 详情查看。

### 4.6 协议插件接口接缝要求

`adapter.ProtocolAdapter`（[adapter.go](file:///home/raolejia/data/myprojects/delens/internal/adapter/adapter.go)）需支持替换模式，并保证 System One 与 Decisions 两插件均通过 `adaptertest` 一致性测试：

- **注入改写能力**：支持传入待跳过的调用方原题下标集合（例如 `Rewrite(req, specs, excludeCallerIndices)` 或扩展 `Inject` 参数），返回实际发往上游的 `upstreamReq`。
- **响应组装能力**：`Assemble` 接收调用方原始请求 `original`、实际发往上游的请求 `upstreamReq`、`upstreamBody` 与以 `original` 题序下标为键的 `overrides`，保证：
  - System One：返回的 `answers` 对象键集合、键顺序与 `original.Questions` 完全一致；
  - Decisions：返回的 `answers` 数组长度、顺序、每项 `name` 与 `original.Questions` 完全一致。

### 4.7 调用方目标题观测缓存契约

当任意调用方决策请求完成解析（`ad.Parse` 成功，且存在已解析的非注入题；包含命中、采样、短路与普通转发请求）时，网关异步采集调用方目标题元数据用于去重缓存：

1. **采集过滤规则**：
   - 仅采集调用方原题（`!q.Injected` 且 `!domain.IsInjectedID(q.ID)`）；
   - 跳过匿名题（`q.ID == ""`，Decisions 无 `name` 的题无法按 ID 精确回填）；
   - 跳过未知题型（`q.Kind == ""`）或 `q.ID` 不满足安全标识符约束（含首尾空白、控制字符或长度 > 256）的题目。
2. **字段脱敏白名单**：
   - 仅采集：`protocol`、`question_id`、`source_type`、`kind`、`option_count`（`categorical` 选项数，其他类型为空/0）、`level_count`（`ordinal` 等级数，其他类型为空/0）、`first_seen_at`、`last_seen_at`；
   - **严禁采集**：调用方载荷原文（`state` / `input`）、题目 `instructions` 自由文本、选项值/描述文本、等级标签/描述文本。
3. **主链路零阻塞与去重节流**：
   - 观测组件（`QuestionObserver`）在内存中维护按 `(protocol, question_id, kind)` 去重的有界表（默认上限 1000 条）：
     - 若该键已存在，且 `source_type`、`option_count`、`level_count` 无变化，且距离上次刷新落库未超过节流窗口（默认 5 分钟），**直接返回，不产生队列和数据库写入**；
     - 若为新题、结构数量变更或超过节流窗口，非阻塞投递到有界异步队列（队满直接丢弃并计告警，绝不阻塞 `/v1/*` 请求主链路），由后台协程批量 `UPSERT` 到数据库。
   - **防爆上限**：数据库表保留最近活跃的最多 1000 条（超限时按 `last_seen_at` 淘汰最旧条目），避免随机题号耗尽存储。

---

## 5. 数据模型、持久化与导入导出

### 5.1 PostgreSQL Schema 变更

新增迁移（延续 `internal/store/migrations/` 编号，如 `00013_category_inject_and_mode.sql`）：

1. **`categories` 表新增 `inject` 列**：
   ```sql
   ALTER TABLE categories
       ADD COLUMN inject BOOLEAN NOT NULL DEFAULT false;
   ```
   - 存量数据迁移策略：历史表中的存量分类此前均要求带 `backfill` 且启用即注入，迁移时对已存在的行可将 `inject` 设为 `enabled`（或对 `backfill IS NOT NULL AND backfill <> 'null'::jsonb` 的存量行置为 `true`），避免升级后已有线上注入分类静默失效。新写入行若未指定则默认 `false`。
2. **全局配置单行表 `gateway_settings`**：
   ```sql
   CREATE TABLE gateway_settings (
       id             INTEGER     PRIMARY KEY CHECK (id = 1),
       injection_mode TEXT        NOT NULL DEFAULT 'append',
       version        BIGINT      NOT NULL DEFAULT 0,
       updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
   );
   INSERT INTO gateway_settings (id, injection_mode, version)
   VALUES (1, 'append', 0)
   ON CONFLICT (id) DO NOTHING;
   ```
   - `injection_mode` 合法值校验由仓库层执行（`append` / `replace`），遵循表注释“数据库约束不硬编码枚举，避免未来扩展锁死读取”的既有风格。
   - 更新 `injection_mode` 与规则/分类/档案共用 `rules_revision` 递增及 `pg_notify('delens_rules', ...)` 通知，由热更新监听器整体构建并原子替换 `snapshot.Snapshot`。
3. **调用方目标题观测缓存表 `observed_questions`**：
   ```sql
   CREATE TABLE observed_questions (
       protocol      TEXT        NOT NULL CHECK (protocol <> ''),
       question_id   TEXT        NOT NULL CHECK (question_id <> ''),
       kind          TEXT        NOT NULL CHECK (kind <> ''),
       source_type   TEXT        NOT NULL DEFAULT '',
       option_count  INTEGER     NOT NULL DEFAULT 0,
       level_count   INTEGER     NOT NULL DEFAULT 0,
       first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
       last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
       PRIMARY KEY (protocol, question_id, kind)
   );
   CREATE INDEX idx_observed_questions_last_seen ON observed_questions (last_seen_at DESC);
   ```
   - `observed_questions` 是运行时观测辅助缓存，**不属于配置集**，不递增 `rules_revision`、不触发快照热更新，也不包含在 `config export` / `config import` 中。
4. **完全替换映射模式（ADR-0011，迁移 `00019_full_replace_mode.sql`）**：
   ```sql
   ALTER TABLE question_profiles
       ADD COLUMN synthesize BOOLEAN NOT NULL DEFAULT false;
   ALTER TABLE policy_groups DROP CONSTRAINT policy_groups_injection_mode_check;
   ALTER TABLE policy_groups ADD CONSTRAINT policy_groups_injection_mode_check
       CHECK (injection_mode IS NULL OR injection_mode IN ('append', 'replace', 'full_replace'));
   ALTER TABLE audit_events
       ADD COLUMN caller_questions_forwarded   INTEGER NOT NULL DEFAULT 0,
       ADD COLUMN caller_questions_replaced    INTEGER NOT NULL DEFAULT 0,
       ADD COLUMN caller_questions_synthesized INTEGER NOT NULL DEFAULT 0;
   ```
   - 存量档案升级后 `synthesize = false`，完全替换不会对它们做档案合成；存量审计行三列为 0。

### 5.2 校验规则（`risk.ValidateCategory` 与配置校验）

| 校验项 | 规则 |
| --- | --- |
| `code` | 必填，匹配 `^[a-z][a-z0-9_]{1,62}$` |
| `name` | 必填，去空白后非空 |
| `degrade` | 必填，`open` 或 `close` |
| `kind` | 必填，`binary`、`categorical` 或 `ordinal` |
| `criteria` | 当 `inject = true` 时**必填**（去空白后非空）；当 `inject = false`（仅规则归类）时**允许为空** |
| `question` | 当 `inject = true` 时必须满足对应 `kind` 的完整校验（`categorical` 至少 1 个合法选项、键值不重复；`ordinal` 2–10 个非空标签等级）；当 `inject = false` 时若未填可允许空定义，若填写了仍校验字段不串型 |
| `overrides` | 若填写，沿用现有逐协议覆盖一致性校验 |
| `backfill` | **可选（允许 `null`）**。若非 `null`：`trigger` 按源分类 `kind` 与源选项/等级集校验；`target.id` 合法且不得以 `__delens_` 开头；`target.kind` 可空（省略沿用分类 `kind`），非空须为合法标准类型；`high_risk` 与 `safe` 统一按目标类型 `targetKind` 的通用值域校验（`binary` 概率 `[0,1]`、`categorical` 非空 string/bool、`ordinal` 等级 `0..9`，不再强绑源分类选项/等级集），运行时由协议插件 `Render` 对照实际目标题精确校验 |
| `injection_mode` | 仅允许 `append`、`replace` 或 `full_replace` |
| 问题档案 `synthesize` | 可选布尔，省略为 `false` |

### 5.3 CLI / GUI JSON 导入导出兼容（`schema_version: 1`）

延续 ADR-0008 严格解析原则，扩展 `ConfigSet` JSON 格式：

```json
{
  "schema_version": 1,
  "injection_mode": "append",
  "rules": [...],
  "categories": [
    {
      "code": "fraud_risk",
      "name": "欺诈风险",
      "criteria": "判断内容是否涉及欺诈。",
      "enabled": true,
      "inject": true,
      "priority": 10,
      "degrade": "close",
      "kind": "binary",
      "question": {},
      "backfill": {
        "trigger": { "min_probability": 0.8 },
        "target": { "id": "caller_q1" },
        "high_risk": { "probability": 1 },
        "safe": { "probability": 0 }
      }
    }
  ],
  "profiles": [...]
}
```

向后兼容约定：
- 顶层 `injection_mode` 为可选字段；导入文件省略时保持数据库当前值（全新环境为 `append`），不意外覆盖现网模式。
- 分类项的 `inject` 为可选字段；旧格式文件省略 `inject` 时，若该分类带非空 `backfill` 则兼容推导为 `true`，否则为 `false`。
- 问题档案项的 `synthesize` 为可选字段；旧格式文件省略时为 `false`。
- `config export` 始终显式输出 `injection_mode`、每条分类的 `inject` 与每条档案的 `synthesize`，保证“导出再导入恒等”。

---

## 6. 管理 API 契约

所有管理接口位于 `/api/` 前缀，沿用 ADR-0009 鉴权（管理员会话）与 CSRF 要求（写操作必带 `X-DeLens-CSRF: 1` 与 `Content-Type: application/json`）：

| 方法与路径 | 说明 | 请求 / 响应要点 |
| --- | --- | --- |
| `GET /api/config/injection-mode` | 读取全局注入模式 | 返回 `{"injection_mode": "append" \| "replace" \| "full_replace"}` |
| `PUT /api/config/injection-mode` | 切换全局注入模式 | 请求 `{"injection_mode": "append" \| "replace" \| "full_replace"}`；校验通过后在事务内更新 `gateway_settings`、递增 `rules_revision` 并发出热更新通知；返回 `{"injection_mode": "...", "saved": true}` |
| `GET /api/categories` | 分类列表 | 每项含 `inject` 与可空 `backfill` |
| `POST /api/categories` | 新建分类 | 接收 `inject` 与可空 `backfill`；校验失败返回 400 `invalid_category` + `problems` |
| `PUT /api/categories/:code` | 更新分类 | 同上；路径与请求体 `code` 须一致 |
| `DELETE /api/categories/:code` | 删除分类 | 若仍被规则引用返回 409 `category_referenced` + `references` |
| `GET /api/profiles` / `PUT /api/profiles` | 问题档案列表与写入 | 每项含 `synthesize`（省略按 `false`） |
| `POST /api/config/import` / `GET /api/config/export` | 导入导出 | 同步支持 `injection_mode`、`inject`、可空 `backfill` 与档案 `synthesize` |
| `GET /api/observed-questions` | 查询观测到的调用方目标题 | 支持可选过滤参数 `protocol`、`kind`、`q`（按题号模糊匹配），按 `last_seen_at DESC` 排序返回去重后的目标题元数据列表 |
| `DELETE /api/observed-questions` | 清理观测缓存（可选参数删单条或清空） | 支持带 `protocol` + `question_id` + `kind` 删除单条，或不带参数清空全部观测缓存（同步清空本实例内存节流表），方便清理历史脏题号 |

---

## 7. 管理控制台 UI 交互规格

### 7.1 「自定义分类」页顶部：全局注入策略栏

位于分类表格上方（[CategoriesSectionV2.vue](file:///home/raolejia/data/myprojects/delens/web/src/views/CategoriesSectionV2.vue)）：

- **全局模式切换器**（单选按钮组 + 切换确认或即时保存提示）：
  - **追加映射模式（`append`）**：保留调用方原题并追加自定义分类，命中时覆盖目标原题答案，未命中保留上游原答案。
  - **替换映射模式（`replace`）**：发往上游前移除被映射接管的调用方原题，由自定义分类完全接管（命中返回高风险值，全未命中返回安全值；未接管原题保持透传）。
  - **完全替换映射模式（`full_replace`）**：在替换模式基础上，未被接管且问题档案开启“允许合成”的调用方原题也不发往上游，按档案安全值作答；其余调用方原题照常上送。切换到该模式时提示“请在问题档案页确认合成许可与覆盖情况”。
- **当前参与上游注入概览**：
  - 展示当前「已启用且开启参与注入」的分类标签（可点击快捷移除或通过多选选择器勾选/取消），让管理员一眼看清到底哪些分类会被发往决策上游，避免无关分类误发。
  - 当切换到 `replace` 模式且存在“开启了注入并绑定了回填目标”的分类时，按 `target.id` 分组简明提示接管关系（例如 `目标题 caller_q1 ← 欺诈风险、竞品引流`）。

### 7.2 分类列表表格

列设计：
1. **名称 & 标识**：主显示中文 `name`，副文案浅色等宽字体展示 `code`；
2. **角色徽章**：自动派生展示「仅规则归类」「仅审计观测」「映射回填 → `<target.id>`」；
3. **类型**：二元 / 选项 / 等级；
4. **参与注入**：内联开关（`el-switch`，受 `enabled` 与 `criteria` 合法性约束；若分类缺判定标准，开启时引导进入编辑框补全）；
5. **优先级 / 降级 / 状态**；
6. **操作**：编辑 / 删除。

### 7.3 新建与编辑分类动态表单

1. **名称与 `code`**：
   - 必填「分类名称」（如“欺诈风险”）；
   - 新建时自动生成合法 `code`（格式 `cat_<8位随机小写字母数字>`，避开已有 `code`），默认折叠在「高级标识（code）」提示行内，点击“自定义”可展开手改；编辑时只读展示。
2. **用途开关**：
   - 「启用此分类」（`enabled`，默认开）；
   - 「参与上游审查（发往决策上游）」（`inject`，新建时默认开；关闭时下方“判定标准 / 问题定义 / 回填映射”折叠隐藏或置为非必填，明确提示“仅用于规则归类与审计统计，不发往上游”）。
3. **问题类型与动态定义（当 `inject = true` 时展示）**：
   - 三选一卡片/单选，直接标注功能区别：
     - **二元（是/否）**：判断单一风险是否成立，上游输出 `0~1` 概率。
       - 判定标准占位示例：`例如：判断内容是否包含诱导转账、仿冒客服或索要验证码等欺诈行为。`
     - **选项（多选一）**：从多个离散选项中单选最匹配的一项。
       - 判定标准占位示例：`例如：判断文本最符合以下哪一种业务风险类型。`
       - **动态选项列表**：每行含「选项值（英文/布尔，如 `scam`）」「选项说明（给上游参考，如 `涉及诈骗或诱导交易`）」和删除按钮，底部提供「+ 添加选项」按钮。
     - **等级（有序评级）**：按从低到高 `2~10` 个等级评估严重程度。
       - 判定标准占位示例：`例如：评估内容的违规严重程度，从无风险到严重违规。`
       - **动态等级列表**：带序号（`0`、`1`、`2`…），每行含「等级名称（如 `严重`）」「等级说明（可选）」和删除/上移下移按钮，底部提供「+ 添加等级」按钮（约束 2–10 项）。
4. **回填映射配置区（当 `inject = true` 时可选开启）**：
   - 开关「映射回填到调用方问题」（开启即配置 `backfill`，关闭则 `backfill = null` 仅审计观测）。
   - 开启后展示：
     - **调用方目标题 ID 与目标题型（`backfill.target.id` / `backfill.target.kind`）**：可搜索且允许自由输入的下拉框（`filterable` + `allow-create`），数据源自动合并 `GET /api/observed-questions` 返回的真实观测目标题与已有分类/问题档案中的题号（去重）：
       - 每个下拉选项展示：`题号/name`、`协议标签（systemone / decisions）`、`标准类型（二元 / 选项 / 等级）`、`选项/等级数` 与 `最近观测时间`；
       - 选中已观测目标题时自动带出对应的目标题型（`target.kind`）与选项/等级数量提示；跨类型目标题标注「跨类型」徽章，支持直接绑定；同时提供独立的目标题型选择器（默认跟随分类类型，可显式切换 `二元 / 选项 / 等级`）；
       - 下拉框旁提供“刷新观测列表”按钮；尚未有调用流量时仍支持手动直接输入（如 `caller_q1` / `1001`）；
       - 附说明“仅当调用方请求包含该题且题型匹配时才注入本分类；多条同源或异源分类可指向同一目标题实现多对一映射，按优先级仲裁”。
     - **触发条件（随分类自身 `kind` 联动）**：
       - `binary`：触发阈值数字（`0~1`，默认 `0.8`）；
       - `categorical`：触发选项多选（直接从上方动态选项列表选择）；
       - `ordinal`：触发最低等级（下拉选上方等级）。
     - **高风险值与安全值（随目标题型 `targetKind` 联动）**：
       - 目标 `binary`：高风险回填概率（默认 `1`）、安全回填概率（默认 `0`）；
       - 目标 `categorical`：支持输入目标选项值（字符串或布尔 `true`/`false`，兼容 Decisions 布尔选项）；当源分类也为 `categorical` 时可快速从源选项填入并允许自由改写；
       - 目标 `ordinal`：高风险回填等级与安全回填等级（整数 `0~9`，若已观测到目标题 `level_count` 则提示合法范围 `0 ~ N-1`）。
     - 注明：当前处于 `replace` 模式时，全未命中将使用此处的“安全回填值”合成返回答案。

### 7.4 「规则」页快捷建分类适配

[RulesSection.vue](file:///home/raolejia/data/myprojects/delens/web/src/views/RulesSection.vue#L57-L84) 中在规则下拉框输入新 `code` 即时建分类时：
- 默认创建 `enabled: true, inject: false, backfill: null, criteria: ''` 的「仅规则归类」分类，不再因缺少 `backfill` 保存失败，也不会在管理员未填写判定标准前误发上游。

### 7.5 「问题档案」页顺带复用观测缓存

[CategoriesSectionV2.vue](file:///home/raolejia/data/myprojects/delens/web/src/views/CategoriesSectionV2.vue#L350-L387) 的问题档案编辑对话框中，「题号/name」输入框同样复用 `GET /api/observed-questions` 作为下拉联想来源，选中后可自动带出对应的 `protocol`、`source_type` 与 `kind`，减少手工核对成本。

### 7.6 问题档案页增强（ADR-0011）

1. **列表**：增加「安全值」列（按类型展示概率 / 选中值 / 等级）与「允许合成」列。
2. **编辑表单**：
   - 「源类型」改为按协议联动的下拉框（systemone：`noul` / `choice` / `score`；decisions：`predicate` / `choice` / `score`；可留空），选中后自动联动标准类型；
   - `categorical` 安全值支持选择值类型（字符串 / 布尔 `true` / `false`），以兼容 Decisions 布尔选项；
   - `ordinal` 安全值在已观测到 `level_count` 时提示并限制合法范围 `0 ~ N-1`（未观测时按 `0~9`）；
   - 新增「允许在完全替换中合成」开关（`synthesize`，默认关），附后果说明：开启后完全替换模式下该题不再获得上游判断，包括命中规则的请求；
   - 表单顶部说明安全值的用途：短路、整体降级 Fail-Open、完全替换中的档案合成（需开启开关）。
3. **覆盖情况视图**：按已观测的调用方目标题（`GET /api/observed-questions`）逐题展示完全替换下的预期答案来源：「分类接管」（列出接管分类）/「档案合成」/「照常上送」，并提供“为该题新建档案”的快捷入口。该视图仅依据配置做静态推断，实际结果仍受单次请求的题数预算与渲染校验影响。

---

## 8. 待研究项与安全约束

- **协议兼容性边界**：System One 与 Decisions 的替换/拼回逻辑继续基于 `doc-derived` fixture 验证语义相等（字段名、顺序、类型、值域）。在未完成目标决策上游真实抓包 fixture 覆盖前（见主规格 §9），不对替换模式下的上游行为与字节级兼容作对外承诺。
- **隐私与审计脱敏**：分类 `criteria`、调用方请求原文、上游完整响应以及调用方题目的 `instructions`/选项描述自由文本均不得写入审计日志、观测缓存或普通错误日志；观测缓存仅保留结构化白名单元数据。
- **厂商中立**：文档、代码、UI 文案与接口命名保持协议通用性，不绑定特定调用方或上游提供商。

---

## 9. 验收标准

1. **后端校验与存储**：
   - 迁移正常执行，存量带回填分类升级后 `inject` 行为不退化；
   - `inject = false` 且 `backfill = null`、以及 `inject = true` 且 `backfill = null` 的分类均能合法创建、更新与导入导出；
   - `injection_mode` 切换通过事务递增 `rules_revision` 并经 `LISTEN/NOTIFY` 热更新至运行快照；
   - `observed_questions` 表按 `(protocol, question_id, kind)` 去重落库，不存任何原文或自由文本，且在内存节流与容量上限下不阻塞主链路。
2. **运行时路由与协议插件**：
   - `inject = false` 的分类永不注入上游，但规则引用与降级聚合正常；
   - 带 `backfill.target.id` 的分类在原请求不含该题时自动跳过，不计入 `INJECTION_SKIPPED`；
   - `append` 模式支持纯审计观测分类及同类/跨类型多对一回填（高优先级胜出）；
   - `replace` 模式在 System One 与 Decisions 两协议上均通过单元测试与 `adaptertest` 契约测试：准确移除被接管原题、保留未接管原题、命中写最高优先级 `high_risk`、全未命中写最高优先级 `safe`、预算不足时触发防漏审保护不移除原题、整次上游失败时 Fail-Open 仍针对原始请求生成安全响应；
   - `full_replace` 模式在两协议上：接管成功的题按回填模板合成、`synthesize = true` 的未接管题按档案安全值合成且不发往上游、其余题照常上送；接管失败的目标题即使有可合成档案也保留上送；没有任何注入时不做改写；审计三项答案来源计数正确；
   - 真实决策请求经过路由后，调用方非注入、非匿名目标题自动进入去重观测缓存，可通过 `GET /api/observed-questions` 查出。
3. **管理控制台 UI**：
   - 顶部可切换全局 `append` / `replace` / `full_replace` 模式并查看/管理参与注入分类；策略组可选 `full_replace`；
   - 问题档案页按 §7.6 展示安全值、允许合成与覆盖情况视图，表单支持源类型联动、布尔选项值与等级范围提示；
   - 新建分类默认自动生成合法 `code`（高级可改），`binary` / `categorical` / `ordinal` 动态表单（含描述字段与示例）与同类/跨类型回填表单可正常端到端保存和回显；
   - 回填目标题与问题档案题号输入框可下拉选择已观测到的调用方目标题（展示协议/类型/最近观测时间，同类型置顶，同时支持手动输入）；
   - 规则页即时建分类可成功保存且默认为「仅规则归类」。
