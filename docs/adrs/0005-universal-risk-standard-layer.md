# ADR-0005：通用风险标准层

- 状态：已接受
- 日期：2026-11-28
- 决策确认日期：2026-11-28

## 背景

自定义分类配置一次后应该能作用于所有决策协议。如果映射直接指向具体协议字段（如某调用方自定义的 `fraud_decision`、OpenAI 的 `risk_category`），管理员要为每个协议重复配置。

## 决策

设计一套协议无关的风险结果表示（通用风险标准层），作为自定义分类和实际协议字段之间的中间层。标准层采用分类设计（`binary`、`categorical`、`ordinal`），记录源协议类型和语义差异以支持可逆映射。

每个协议插件负责把决策上游的结果映射到标准层（入映射），再把标准层结果映射回目标协议字段（出映射）。

### 关键设计决策

1. **二元问题的置信度不对称**：
   - System One `noul` 无原生 `confidence`，OpenAI `predicate` 有。**（订正：官方文档核实 `predicate` 同样没有 `confidence`，见附录 B.1。）**
   - 决策：丢弃置信度信息。System One noul 映射时 confidence 为 null，业务层如需更细致置信度可单独调用决策上游。

2. **评级题的语义差异**：
   - System One `score` 返回浮点期望值，OpenAI `score` 返回整型选中值。**（订正：两者都是各等级索引的概率加权期望，不存在这一语义差异，见附录 B.2。）**
   - 决策：取概率分布最高的等级作为映射值，与 OpenAI 的语义对齐。**（订正：以概率分布为权威表示，不再取"映射值"，见附录 B.2。）**
   - 标准层同时记录原始值和语义标记（`sourceScoreSemantics`），用于逆向映射时验证。

3. **自定义分类等级数一致性**：
   - 同一自定义分类在不同协议上注入的 score 问题必须等级数相同。
   - 决策：配置校验在加载时拒绝不匹配的分类定义。
   - 等级缩放映射策略留待后续版本若有业务需求再实现。

## 后果

- 自定义分类配置只需定义一次，各协议自动继承。
- 未来新协议只需定义到标准层的映射，不改配置逻辑。
- 映射的复杂性隐藏在协议插件内，核心路由层保持简洁。
- 标准层的完整定义见 `docs/research/universal-risk-standard-layer-analysis.md`。

## 附录 A：回填映射、问题定义与标准层细则（2026-11-28）

### A.1 显式回填映射的语义（解决 CONTEXT 与规格的表述矛盾）

> **修订说明（2026-11-30，见 ADR-0010）**：显式回填映射调整为**可选配置**（允许创建仅用于规则归类或仅做审计观测的自定义分类）；并在全局切换为“替换映射模式”时启用此处定义的安全值模板合成未命中响应。

显式回填映射由**协议无关**的配置项组成，不含任何协议字段名：

- 分类 `code`。
- 触发条件，按标准类型定义：`binary` 为概率不低于阈值；`categorical` 为选中值属于给定集合；`ordinal` 为选中等级不低于给定等级。
- 目标问题选择器：指向**调用方请求中**的某个问题（题号或 `name`）。
- 高风险值模板与安全值模板：均以标准层值表示。

运行时由协议插件把标准层模板渲染为目标协议答案，并在触发时覆盖选择器指向的调用方答案；未触发时调用方答案逐字不变。选择器在请求中找不到对应问题时不回填，记录审计说明，不报错。回填只能作用于调用方问题，不得写入注入题或不存在的题号。

### A.2 分类问题定义

分类持有一份**协议中立**的问题定义：binary 的指令；categorical 的有序选项；ordinal 的有序等级及标签。由各协议插件渲染成对应协议的问题。允许可选的逐协议覆盖，但校验必须保证覆盖后选项集合与等级数一致，不一致的分类不进入快照。

### A.3 标准层细则

- ordinal 取最高概率等级时，并列取**较高**等级。
- ordinal 等级数合法范围为 2–10（System One 已核实的共同子集），范围外的分类校验拒绝。
- categorical 的选项值序列化为字符串后键必须唯一：布尔 `true` 与字符串 `"true"` 同时出现视为冲突，校验拒绝。
- 概率之和与 1 的容差为 1e-3，超出视为答案格式异常，按该分类的降级策略处理（ADR-0007 第 4 条）。
- 标准层 `binary.confidence` 保持可空：研究文档对 OpenAI `predicate` 是否返回 `confidence` 的描述前后矛盾，待核实（计划信息缺口 I-02）。**（已按官方文档核实：`predicate` 无 `confidence`，字段仍保持可空；真实响应未核实，I-02 保持开放，见附录 B.1。）**

## 附录 B：协议映射器（TASK-12）的决定与订正（2026-11-28）

### B.1 predicate 没有 confidence（I-02 的官方文档层面核实）

OpenAI 官方 Decisions 文档的 Returns schema 与示例都显示 `predicate` 答案只有 `type`、`name`、`probability`。因此两个协议的二元答案都没有置信度：入映射结果的 `binary.confidence` 恒为 `nil`；出映射对两个协议都丢弃它。字段仍保持可空，以便表达带置信度的未来协议。核实仅基于官方文档（`doc-derived`），没有真实抓包（I-01），I-02 保持开放。

### B.2 score 是加权期望，概率分布是 ordinal 的权威表示（订正决策 2）

官方指南说明 Decisions `score` 是各等级索引的概率加权期望（示例 1.1 = 0.1×0 + 0.7×1 + 0.2×2，可落在两个等级之间）；System One 的 OpenAPI 示例同理（1.7 = 0.1×1 + 0.8×2）。决策 2 中"OpenAI 返回整型选中值、取最高概率等级对齐"的前提不成立。订正如下：

- 标准层 `ordinal` 以**概率分布**为权威表示。选中等级需要时由 `Argmax`（并列取较高，附录 A.3）从分布导出，不存储；加权期望由分布重算。
- `domain.ScoreMostLikely`（`most_likely`）被删除：没有任何协议产生这种语义。目前 `SourceScoreSemantics` 对两个协议恒为 `expected_value`；保留该字段与 `ScoreSemantics` 类型，是为了让未来返回"选中等级"的协议可以新增取值而不改标准层形状。
- `SelectedScore` 只记录上游报告的原值（审计用）。入映射只校验它落在 `[0, 等级数-1]`，**不与分布交叉核对**（不对上游的取整行为作假设）；出映射**不使用**它。
- 出映射（System One 与 Decisions 相同）：`score` = 归一化后分布的加权期望（`domain.ExpectedScore`，四舍五入到 12 位小数以消除浮点累加噪声，使 1.7 输出为 1.7），`legend`/`label` 取自目标请求的等级定义，`probabilities` 原样输出。
- 已知有损点（由 `internal/adapters` 的往返测试固定）：期望值与最高概率等级可以不同，只读 `score` 字段的使用方与基于分布的触发判断可能不一致，取整策略属业务问题（I-06，保持开放）；与分布不一致的上游 `score` 原值在往返后被分布重算值替换；等级标签以目标请求的定义为准。

### B.3 标准层纯函数下沉到 domain，risk 薄转发

`Argmax`（并列取较高）、`ExpectedValue`、`ExpectedScore`、`Normalize`、`NormalizeMap`、`LevelProbabilities`、`OptionKey`、`ProbabilityTolerance`（1e-3）、`ErrMalformedDistribution` 位于 `internal/domain/standardmath.go`，只依赖标准库。

- 原因：协议插件不得 import `risk`（ADR-0004 附录 A.1），但入/出映射都需要与 `risk` 完全相同的语义（并列取较高、容差 1e-3）。把函数在两个插件里各写一份会让语义分叉。
- `internal/risk` 保留同名导出符号，作为对 domain 的薄转发：对外 API 与测试不变，`risk.ErrMalformedDistribution` 与 `domain.ErrMalformedDistribution` 是同一个值，`errors.Is` 两侧都成立。
- **为什么不新建包**（如 `internal/standard`）：这些函数是对 `domain` 中标准层类型（`StandardResult`、`OrdinalResult`……）的纯计算，没有独立的依赖或变化节奏；新包只会多一层 import 路径与 archtest 登记，并让 `domain`（所有包都能引用的通用叶子）与它之间出现拆分理由不足的边界。`domain` 的包注释已改为"数据类型 + 标准层纯函数"。校验分类与档案的逻辑仍留在 `risk`，不下沉。

### B.4 接口形态

`adapter.ProtocolAdapter` 的签名**不变**。入映射由接口方法 `ToStandard` 提供；计划中的 `FromStandard` 以各插件包的包级函数 `FromStandard(req, question, result)` 提供（基于 `StandardResult`，不依赖插件状态），用于跨协议往返；接口的 `Render` 仍面向 `StandardValue`（安全值与回填模板）。`FromStandard` 不在接口里，网关当前不需要它。

### B.5 映射规则摘要

- 入映射（任一失败返回包装 `adapter.ErrMalformedAnswer` 的错误，分布类问题同时可用 `errors.Is(err, domain.ErrMalformedDistribution)` 识别）：答案类型与问题一致；概率各项在 [0,1]、和与 1 的差不超过 1e-3（概率按上游原值保留，不被归一化改写）；选项集合/等级键与请求一致，选中值在选项集合内（布尔 `true` 与字符串 `"true"` 是不同选项）；运行时等级数与请求一致；`confidence`（若有）在 [0,1]；Decisions 的 choice/score 必须带 `confidence`。错误消息不含选项名等来自请求的内容。
- categorical：System One 的概率对象与 Decisions 的概率数组统一为以 `OptionKey` 为键的对象；`sourceChoices` 按请求书写顺序记录原始类型，数组式协议带 `originalIndex`，对象式协议没有。出映射以**目标请求的选项定义**（顺序与类型）为准，结果的概率键必须恰等于选项集合；`sourceChoices` 用于审计与同协议核对，不决定出映射的顺序。
- Decisions 的 `refusal` 映射为 `StandardResult.Refusal`；可以渲染回 Decisions，无法渲染为 System One（返回 `ErrMalformedAnswer`）。
- 置信度缺失时出映射采用 DeLens 约定值 1（与 `Render` 一致；不代表模型置信度）。该策略仍属待确认（研究文档 §6.3），不是对业务含义的承诺。
- 不做等级缩放：目标问题等级数与结果不一致直接拒绝（决策 3）。

### B.6 测试位置

跨协议往返矩阵（System One → 标准层 → Decisions → 标准层 → System One，及反向）位于 `internal/adapters` 的外部测试包，输入为两个插件的 `verified` fixture；这是唯一同时 import 两个插件的位置（`internal/adapters` 在 archtest 中登记为无内部依赖的包，测试 import 不受规则检查）。往返矩阵不构成字节级兼容的依据：fixture 全为 `doc-derived`，I-01 保持开放。
