# DeLens 第一阶段实施计划（拆分版）

- 状态：**v1.0**（阶段一已完成，TASK-01–TASK-22 全部实现，验收门槛测试 G1–G6 通过）。用户已确认第 4 节全部 OD 的建议默认，PRE-00 已完成（决议落地位置见第 4 节末尾的对照表）。
- 日期：2026-11-28
- 上位文档：[初始化与第一阶段计划](./initialization.md)（总目标与验收门槛）、[规格](../specs/decision-audit-gateway.md)、ADR-0001 至 ADR-0006、[通用风险标准层调研](../research/universal-risk-standard-layer-analysis.md)。
- 执行方式：按 `subagent-driven-development` 技能的 plan 规格编写。本文第 8 节每个 `## Task TASK-NN` 块字段齐全（Goal / Acceptance / Dependencies / Test seam / Checklist），可直接作为 `plan=` 输入。

本文只做拆分与依赖分析，不包含实现。涉及协议、数据模型、路由策略的变更，须先按 `AGENTS.md` 更新 `docs/specs/`、`docs/adrs/` 或 `docs/research/`（见 PRE-00）。

---

## 1. 范围与非目标

### 1.1 范围（阶段一）

最小可验证核心：两个协议插件（System One、Decisions）、载荷抽取、规则快照与热更新、四态（含 OD-04 提议的第五态）路由、通用风险标准层与映射、自定义分类注入/回填、PostgreSQL 迁移与审计事件、一次性 OIDC 初始化与最小会话/管理员授权、前端骨架与初始化/登录页面。

### 1.2 非目标（阶段二，不在本计划内）

- 上游多端点健康检查、轮询与重试策略（阶段一只支持每协议单端点，无重试）。
- 审计分区创建、TTL 清理、大规模批量写入调优。
- 管理控制台：规则仿真、审计检索、一键加词、分类/规则的可视化编辑。
- 性能基准结论（P99、吞吐、热更新延迟、采样漏检率）。阶段一只交付基准测试脚手架，不产出对外承诺。
- 图片、`box`、multipart、流式、等级缩放映射、跨协议运行时桥接（见 OD-07）。

### 1.3 与现有文档的对应

| `initialization.md` 阶段一条目 | 本计划任务 |
| --- | --- |
| 1 Go 模块、HTTP 入口、配置 | TASK-01（另含 TASK-02 前端骨架、TASK-03 PG 基线） |
| 2 两协议 fixture | TASK-05（框架）、TASK-07、TASK-08（各自 fixture 内容） |
| 3 载荷抽取器 | TASK-04 |
| 4 规则快照与热更新 | TASK-09、TASK-10 |
| 5 协议插件接口与两个插件 | TASK-06、TASK-07、TASK-08 |
| 6 四态路由 | TASK-17、TASK-18 |
| 7 标准层、注入、回填映射 | TASK-11、TASK-12、TASK-13、TASK-14 |
| 8 PostgreSQL 迁移 | TASK-03、TASK-10、TASK-13、TASK-19（各任务自带自己的表/列） |
| 9 OIDC 初始化、管理员、会话 | TASK-19、TASK-20、TASK-21 |
| （计划新增） | TASK-15 上游客户端、TASK-16 审计、TASK-22 验收收尾 |

新增的三项是 `initialization.md` 未单列但验收门槛必需的：没有上游客户端无法验证短路外路径，没有审计写入无法验证"原文不入库"，没有收尾验收无法逐条核对门槛。

---

## 2. 现状基线（2026-11-28 核查）

- 仓库仅含文档，`cmd/server/` 为空目录，无 `go.mod`、`internal/`、`web/` 内容，`.github/` 为空。
- 远程：`https://github.com/EquentR/delens.git`，`gh` 已登录。
- 本机工具链：Go 1.25.6、Node 24.18、Docker 26.1、Python 3.13（仅用于脚本）。规格要求 Go 1.21+、Node 18+、PostgreSQL 16+。
- 未创建 GitHub Issues。
- `.gitignore` 已忽略 `dist/`、`.env*`、`*.key`；嵌入前端产物的目录不得命名为 `dist`（见 TASK-02）。

---

## 3. 前置：PRE-00 与 PRE-01（run 外，必须先于任务执行）

`subagent-driven-development` 要求 spec 与 plan 在 run 期间不变（否则 run 作废）。PRE-00 会修改规格，因此必须在 run 开始前完成。PRE-00 与 PRE-01 不是 plan 任务块，不进入 SDD 台账。

### PRE-00 契约缺口收敛（文档，需用户决策）

产出：把第 4 节 OD 清单的决议写入 `docs/specs/decision-audit-gateway.md`、`CONTEXT.md`、`docs/adrs/`（新增 ADR-0007，并在 ADR-0003、0004、0005、0006 追加附录），保留仍未解决的"待研究"标记，然后回写本计划任务块。

完成判据：
- 每个 OD 在文档中有决议、日期和影响任务；与建议默认不同的决议要同步修改受影响任务块的 Acceptance。
- 规格与 `CONTEXT.md` 对"显式回填映射""路由状态"等术语无互相矛盾的表述。
- 仍无法确定的项明确标注"待研究"，并在第 5 节信息缺口登记中有对应条目。
- 本文升级为 v1.0，执行 `plan=docs/plans/phase-1-implementation.md`、`spec=docs/specs/decision-audit-gateway.md` 时计算合同哈希。

### PRE-01 创建 GitHub Issues（外部副作用，PRE-00 之后）

交接清单第一项。每个 TASK 一个议题，标题 `[P1] TASK-NN 标题`，正文取自任务块的 Goal、Acceptance、Dependencies，依赖以 `Blocked by #n` 列出；标签 `phase-1`、`area:*`。议题编号回填到第 9 节的映射表。创建议题为对外可见的写操作，需用户在确认本计划后明示执行。校验方式：脚本比对 `gh issue list --json` 与第 5 节依赖表，边数和端点必须完全一致。

---

## 4. 待决事项（OD）与建议默认

以下是阅读规格、ADR、研究文档和交接文档后发现的缺口或相互矛盾之处。每一项都影响实现的合同，按 `AGENTS.md` 要求显式指出，不基于假设实现。"建议默认"是本计划采用的暂定方案，待 PRE-00 确认。

| ID | 缺口 | 证据 | 建议默认 | 影响任务 |
| --- | --- | --- | --- | --- |
| OD-01 | **回填语义矛盾**：`CONTEXT.md` 称显式回填映射"不涉及具体协议字段"，规格 §4.1 称它"指定标准层结果如何回填目标协议字段，含触发阈值和安全/高风险值模板"。回填写到哪个字段不明。 | CONTEXT 管理术语；规格 §2.6、§4.1 | 回填映射 = `{分类 code, 触发条件（标准层概率/等级阈值）, 目标调用方问题选择器（题号或 name）, 标准层高风险值模板, 标准层安全值模板}`，与协议无关；由协议插件把模板渲染成目标协议的答案，覆盖调用方指定问题的答案。未触发时不改动。 | 11、13、14 |
| OD-02 | **自定义分类问题定义形态**：规格要求"同一分类在所有协议上的 score 等级数必须相同，校验拒绝不匹配"，隐含逐协议定义；但标准层本身协议无关，逐协议定义会让"配置一次、各协议继承"落空。 | 规格 §4.1；ADR-0005 | 分类持有一份**协议中立**的问题定义（binary 指令；categorical 有序选项；ordinal 有序等级及标签），由插件渲染成各协议问题；允许可选的逐协议覆盖，校验保证覆盖后等级数/选项集一致。 | 11、13、14 |
| OD-03 | **短路安全值的极性**：对任意调用方问题，"安全值"取决于问题语义（`noul` 问"是否违规"时安全是 0，问"是否合规"时安全是 1）。仅凭类型有 fixture 就生成安全响应，可能给出错误结论。 | 规格 §2.5；ADR-0002 | 只有"已登记审计问题档案"的问题才可短路：fixture 中定义每个类型的响应结构，**安全值由配置的问题档案（指令匹配或题号约定）声明**；未声明档案的问题一律转发。阶段一路径：档案以最简形式（按题号/ name 精确声明安全值）落在分类/配置中。待用户确认是否接受此约束；否则需给出替代的安全值来源。 | 06、07、08、17、18 |
| OD-04 | **路由状态缺口**：规格 §2.5 第 4 条（规则未命中、未采样、某类型无 fixture → 转发并记录未知类型）没有对应的状态名；四态中任何一个都会污染统计。载荷抽取被截断（超深度/超 64 KiB）或请求含不支持特性（图片、`box`、multipart、流式）时的路由也未定义。 | 规格 §2、§4.2 | 增加第五态 `MISS_FORWARD`，并增加路由原因码：`UNKNOWN_QUESTION_TYPE`、`UNSUPPORTED_FEATURE`、`UNPARSEABLE`、`EXTRACT_TRUNCATED`、`SAFE_VALUE_UNDECLARED`。抽取被截断时**禁止短路**（未扫描部分可能含风险）；不支持特性原样透传、不注入。 | 04、06、16、17、18 |
| OD-05 | **注入规则未定义**：注入范围（规则命中是否只注入关联分类，盲测采样是否注入）、System One 共 16 题的预算（含调用方自带题）、注入题的题号/name 命名空间、超预算时的行为、注入题答案从响应剥离的规则。 | 规格 §2.5、§3 | 命中与采样均注入**所有启用分类**（字面执行规格）；注入题追加到题序末尾，System One 键为 `__delens_<code>`、Decisions 的 `name` 为同值，调用方题号以该前缀开头则整请求按 `UNSUPPORTED_FEATURE` 透传；超预算按分类优先级截断，被跳过的分类写入审计并按长期事件保留；响应中按键/末尾位置剥离注入题。 | 14、18 |
| OD-06 | **降级输出未定义**：Fail-Open / Fail-Close 对调用方具体返回什么；多个分类策略冲突时如何取舍；Decisions 的单题 `refusal` 如何算。 | 规格 §2.7、CONTEXT | Fail-Open → 返回协议安全响应（需 OD-03 档案，缺档案则返回协议错误）；Fail-Close → 返回协议风格的 5xx 错误（错误体形状见 OD-08）；注入分类/命中规则关联分类中**任一** Fail-Close 即整体 Fail-Close；无关联分类时取全局默认（配置，默认 Fail-Open）。注入题的 `refusal` 按该分类降级策略处理；调用方题的 `refusal` 原样返回。 | 17、18 |
| OD-07 | **上游约束**：上游协议与调用协议的关系、凭证来源、阶段一是否做运行时协议桥接。 | 规格 §1、§9 | 阶段一：每个调用协议配置一个上游端点，上游协议与调用协议相同（透传 + 注入）；凭证走环境变量；跨协议桥接仅在标准层映射单元测试层面验证，运行时不桥接。 | 15、18 |
| OD-08 | **本地拒绝与错误体形状**：哪些请求在本地拒绝、哪些透传给上游由上游返回原生错误；两个协议的错误体格式在已核实资料中均未完整给出。 | 研究文档"待核实"；规格 §9 | 能透传则透传（保证上游原生错误）；本地仅拒绝 body 超限、非 JSON、无法转发的情况。本地错误体先按官方文档/OpenAPI 的公开形状生成，fixture 标 `doc-derived`，保留"待研究"标记，不承诺字节级兼容。 | 05、07、08 |
| OD-09 | **白名单语义与文本归一化**：规格写"依次执行白名单、关键词、正则"，未定义白名单命中后是整体放行还是区间豁免。整体放行允许攻击者拼接白名单词绕过检测。归一化（大小写折叠、全半角）也未定义。 | 规格 §2.4 | 白名单做**区间豁免**：关键词/正则命中区间被某个白名单区间完全覆盖才豁免；整体放行不做。归一化仅做 Unicode 简单大小写折叠，不引入 NFKC（避免新增依赖）；变更须经基准与评审。 | 09 |
| OD-10 | **Fixture 出处等级与短路启用门槛**：目前没有真实抓包，所有 fixture 只能源自官方文档示例（`doc-derived`）。是否允许 `doc-derived` 开启短路。 | ADR-0002；研究文档 | fixture 带出处等级：`captured`（脱敏真实请求/响应）与 `doc-derived`；配置 `fixtures.min_level` 默认 `doc-derived`，可调为 `captured`；覆盖率报告同时列出两个等级。所有文档与 README 不得据此声称字节级兼容或省费率。 | 05、07、08、17 |
| OD-11 | **标准层细则**：ordinal 取最高概率等级时的并列规则；等级数范围（TypeSafe OpenAPI 1–10、百炼 2–255、研究文档共同子集 2–10，三处不一致）；布尔选项序列化后 `"true"` 与字符串 `"true"` 的键冲突；概率和不为 1 的容差。 | ADR-0005；研究文档 §1.1、§3.3 | 并列取较高等级；等级数合法范围 2–10（共同子集），范围外分类校验拒绝；同一 categorical 中序列化后键重复则校验拒绝；概率和容差 1e-3（超出视为 malformed）。 | 11、12 |
| OD-12 | **审计表分区与测试库**：分区策略待研究，但表一旦建成再改成分区表需要重建；集成测试需要真实 PostgreSQL。 | ADR-0001；规格 §8、§9 | 审计表按 `created_at` 声明为 RANGE 分区父表，仅建 default 分区，不建时间分区与 TTL 任务（阶段二）；GORM 主键含 `created_at`；测试库使用 `DELENS_TEST_DATABASE_URL` 指向 Docker PG16，集成测试带 build tag `integration`，CI 用 service container 强制运行（缺少变量时 CI 失败而非静默跳过）。 | 03、16 |
| OD-13 | **OIDC 初始化的抢占风险**：未初始化的实例对任何可达者开放初始化入口，攻击者可录入恶意 IdP 并成为管理员；ADR-0003 只提"安全可达的初始化入口"。加密密钥来源与会话策略也未写。 | ADR-0003；规格 §5 | 首次启动生成**一次性初始化令牌**，仅在服务日志打印一次、库中只存哈希，初始化 API 必须携带；应用密钥来自 `DELENS_APP_KEY`（32 字节 base64），库中记录 `key_version` 为轮换预留；会话为库存哈希的随机令牌 Cookie（HttpOnly、Secure、SameSite=Lax），OIDC 配置变更递增 `config_epoch` 使全部会话失效。 | 19、20、21 |
| OD-14 | **阶段一配置入口**：阶段一没有管理控制台，规则与分类如何写入。 | 初始化计划阶段二 | 提供 CLI 子命令 `delens config import|export <json>`，走与服务相同的仓库层（校验 + 事务 + 通知）；不开放未鉴权 HTTP 写接口。 | 13 |
| OD-15 | **依赖补充清单**：ADR-0006 未覆盖的依赖：`vue-router`、TypeScript/`vue-tsc`、Vitest、`go-oidc` + `golang.org/x/oauth2`、关键词匹配库（若基准证明需要）、包管理器。 | ADR-0006 | 在 ADR-0006 追加附录：`vue-router`、TypeScript、Vitest、npm（锁文件入库）、`coreos/go-oidc/v3` + `x/oauth2`；关键词匹配先用标准库实现，仅当基准在代表性规模下证明不足时再评审引入 Aho-Corasick 库。 | 02、09、19 |

**决议落地对照（PRE-00 完成，2026-11-28）**

| OD | 落地位置 |
| --- | --- |
| OD-01、OD-02、OD-11 | ADR-0005 附录 A；规格 §4.1；CONTEXT.md |
| OD-03、OD-04、OD-05、OD-06、OD-07、OD-08 | ADR-0007；规格 §2.5、§2.7、§4.2；CONTEXT.md |
| OD-09 | 规格 §2.4 |
| OD-10 | ADR-0002 附录 A |
| OD-12 | ADR-0001 附录 A |
| OD-13 | ADR-0003 附录 A；规格 §5 |
| OD-14 | ADR-0008 |
| OD-15 | ADR-0006 附录 A |

ADR-0007 引入了**问题档案**（按协议与题号/`name` 声明安全值），它成为新的配置对象：TASK-11 负责其模型与校验，TASK-13 负责持久化与 CLI 导入，TASK-17 在短路判定中使用。

---

## 5. 全局分析

### 5.1 任务依赖 DAG（节点：TASK；边：A → B 表示 B 依赖 A）

```mermaid
flowchart TD
  T01[01 Go 骨架/配置/HTTP/CI]
  T02[02 前端骨架]
  T03[03 PG 迁移基线与存储层]
  T04[04 载荷抽取器]
  T05[05 Fixture 框架]
  T06[06 标准载荷与协议插件接口]
  T07[07 System One 插件]
  T08[08 Decisions 插件]
  T09[09 规则快照与匹配器]
  T10[10 规则热更新]
  T11[11 通用风险标准层]
  T12[12 协议映射器]
  T13[13 自定义分类持久化与配置导入]
  T14[14 注入/结果解析/回填]
  T15[15 上游客户端]
  T16[16 审计事件与有界队列]
  T17[17 四态路由引擎]
  T18[18 网关端到端装配]
  T19[19 OIDC 初始化后端]
  T20[20 登录/会话/管理员授权]
  T21[21 初始化与登录前端]
  T22[22 验收收尾与基准脚手架]

  T01 --> T02 & T03 & T04 & T05 & T09 & T15 & T19
  T01 --> T06
  T05 --> T06
  T04 --> T07 & T08
  T05 --> T07 & T08
  T06 --> T07 & T08 & T11 & T15 & T16 & T17
  T03 --> T10 & T13 & T16 & T19
  T09 --> T10 & T17
  T07 --> T12 & T18
  T08 --> T12 & T18
  T11 --> T12 & T13
  T10 --> T13 & T18
  T12 --> T14
  T13 --> T14
  T14 --> T18
  T15 --> T17
  T16 --> T17
  T17 --> T18
  T19 --> T20
  T02 --> T21
  T20 --> T21
  T18 --> T22
  T21 --> T22
```

### 5.2 依赖表与机器校验

下表是权威来源（与第 8 节各任务块 `Dependencies` 一致）。有效性已用脚本验证：无环、编号顺序即合法拓扑序。

| 任务 | 直接依赖 | 规模 | 层（最长路径深度） |
| --- | --- | --- | --- |
| TASK-01 | — | M | 0 |
| TASK-02 | 01 | M | 1 |
| TASK-03 | 01 | M | 1 |
| TASK-04 | 01 | S | 1 |
| TASK-05 | 01 | M | 1 |
| TASK-06 | 01, 05 | L | 2 |
| TASK-07 | 04, 05, 06 | L | 3 |
| TASK-08 | 04, 05, 06 | L | 3 |
| TASK-09 | 01 | M | 1 |
| TASK-10 | 03, 09 | L | 2 |
| TASK-11 | 06 | M | 3 |
| TASK-12 | 07, 08, 11 | L | 4 |
| TASK-13 | 03, 10, 11 | L | 4 |
| TASK-14 | 12, 13 | L | 5 |
| TASK-15 | 01, 06 | M | 3 |
| TASK-16 | 03, 06 | M | 3 |
| TASK-17 | 06, 09, 15, 16 | L | 4 |
| TASK-18 | 07, 08, 10, 14, 17 | L | 6 |
| TASK-19 | 01, 03 | L | 2 |
| TASK-20 | 19 | L | 3 |
| TASK-21 | 02, 20 | M | 4 |
| TASK-22 | 18, 21 | M | 7 |

规模：S ≤ 半天、M ≈ 1 天、L ≈ 2 天以上（单个实现代理含评审修复轮次，估算仅用于排期，不是承诺）。

### 5.3 拓扑波次、关键路径、并行性

| 波次 | 可并行任务 |
| --- | --- |
| 0 | 01 |
| 1 | 02、03、04、05、09 |
| 2 | 06、10、19 |
| 3 | 07、08、11、15、16、20 |
| 4 | 12、13、17、21 |
| 5 | 14 |
| 6 | 18 |
| 7 | 22 |

- **关键路径**（8 个节点）：`01 → 05 → 06 → 07 → 12 → 14 → 18 → 22`。其中 06（插件接口）和 14（注入回填）最容易拖延，应优先评审其接口。
- **次关键路径**：`01 → 03 → 10 → 13 → 14`，以及 OIDC 支线 `01 → 03 → 19 → 20 → 21 → 22`。OIDC 支线与网关主线在 TASK-22 汇合，互相独立，可由不同工作树并行推进。
- **SDD 默认串行**：`subagent-driven-development` 一次只处理一个任务。串行时采用编号顺序（已是合法拓扑序，且同波次内按编号保持稳定）。上表的并行性只描述依赖允许的上限；若要并行执行，须用户明确授权隔离工作树并自行合并，台账与 baseline 需相应调整。
- **跨任务契约变更的回流**：最终评审若发现问题，按 SDD 规则路由到最早受影响任务；下游受影响任务由本节反向依赖确定：
  - 06 变更 → 07、08、11、15、16、17、18
  - 11 变更 → 12、13、14、18
  - 12 变更 → 14、18
  - 14 变更 → 18
  - 17 变更 → 18

### 5.4 包依赖 DAG（防环约束）

阶段一目录布局（模块路径 `github.com/EquentR/delens`；`web/` 前端，产物输出到 `internal/webui/assets`）：

```text
cmd/server/                 入口：serve、migrate、config 子命令
internal/config/            环境变量配置（无 OIDC 字段）
internal/domain/            标准载荷、问题、标准层结果、路由状态等纯类型，以及标准层纯函数（standardmath.go，ADR-0005 附录 B）；仅标准库
internal/fixture/           fixture 格式、加载、覆盖率注册表
internal/extract/           载荷文本抽取
internal/adapter/           协议插件接口、注册表、adaptertest 一致性测试套件
internal/adapters/          插件父目录；仅含文档与跨协议往返的外部测试包（唯一可同时 import 两个插件处）
internal/adapters/systemone/  System One 插件（含 mapper、fixtures）
internal/adapters/decisions/  Decisions 插件（含 mapper、fixtures）
internal/rules/             规则定义、构建、匹配器
internal/snapshot/          不可变快照与原子持有者（组合 rules 与 risk）
internal/risk/              通用风险标准层：分类、校验、回填映射、标准层辅助函数
internal/custom/            注入、上游结果解析、回填应用
internal/upstream/          决策上游客户端
internal/audit/             审计事件、有界队列、写入器
internal/router/            路由决策与降级
internal/store/             GORM 模型、仓库、goose 迁移、pgx LISTEN 监听
internal/auth/              OIDC、加密、会话、管理员授权
internal/gateway/           Gin 处理器与端到端装配
internal/server/            Gin 引擎、中间件、静态资源、管理 API 挂载
internal/webui/             go:embed 前端产物
web/                        Vue 3 前端
```

允许的 import 方向（`A → B` 表示 A 可以 import B；未列出的方向一律禁止），由 TASK-01 建立的架构测试（`go list -deps` 断言）强制，并随任务逐步补充：

```mermaid
flowchart LR
  gateway --> router & custom & adapter & snapshot & extract & upstream & audit & domain
  server --> gateway & auth & webui & config
  router --> domain & upstream & audit & adapter & snapshot
  custom --> domain & risk & adapter
  snapshot --> rules & risk
  adapters_systemone --> adapter & domain & fixture & extract
  adapters_decisions --> adapter & domain & fixture & extract
  adapter --> domain & fixture
  risk --> domain
  rules --> domain
  upstream --> domain
  audit --> domain & store
  auth --> store
  store --> domain & rules & risk
  cmd --> server & store & config
```

硬约束：
- `domain`、`fixture`、`extract` 不 import 任何其他内部包（`adapter` 引用 `fixture` 的覆盖率类型，方向为 `adapter → fixture`）。
- 核心包（`router`、`custom`、`rules`、`risk`）**不得 import** `adapters/*`；协议差异只通过 `adapter` 接口进入核心（ADR-0004）。
- `adapters/*` 之间互相不 import；跨协议行为仅在 `_test` 外部测试包中同时引入两者。
- `internal/store` 不依赖 Gin；`router` 不依赖 Gin；Gin 只出现在 `server`、`gateway`、`auth` 的 HTTP 层文件。
- TASK-09 约定 `snapshot` 先只组合 `rules`，TASK-13 再扩展加入 `risk`，不产生 `rules → risk` 方向。

### 5.5 请求数据流 DAG（运行时，单请求，无环）

```mermaid
flowchart TD
  A[入口 /v1/systemone | /v1/decisions] --> B[adapter.Parse<br/>大小、字段、trace id]
  B -->|透传: 不支持特性/无法解析| P[原样转发上游<br/>MISS_FORWARD]
  B --> C[extract 抽取文本<br/>深度16、扫描64KiB]
  C --> D[snapshot.Match<br/>白名单区间豁免、关键词、RE2]
  D --> E[router.Decide<br/>四/五态]
  E -->|MISS_BYPASS| F[adapter.SafeResponse]
  E -->|HIT / SAMPLED / FORWARD| G[custom.Inject<br/>追加启用分类问题]
  G --> H[upstream.Do]
  H -->|失败| I[降级: Fail-Open/Close]
  H -->|成功| J[adapter.ParseUpstream<br/>分离调用方答案与注入答案]
  J --> K[mapper: 入映射 → 标准层]
  K --> L[回填映射: 阈值/模板]
  L --> M[adapter.Compose<br/>剥离注入题、回填、原协议格式]
  F --> N[响应]
  I --> N
  M --> N
  P --> N
  N --> O[audit.Emit<br/>有界队列、不含原文]
```

配置变更流（独立于请求流，同样无环）：`写库 + pg_notify（事务内）→ 监听 goroutine → 全量构建候选快照 → 校验 → 原子替换（失败保留旧快照）`。

### 5.6 验收门槛追溯矩阵

门槛编号对应 `initialization.md` 的"当前验收门槛"，自上而下 G1–G6。

| 门槛 | 含义 | 由哪些任务共同保证 | 最终验证点 |
| --- | --- | --- | --- |
| G1 | 未知 question 类型不生成未经验证的短路响应 | 05、07、08、17、18 | TASK-17 属性测试（bypass ⇒ 全部类型有已验证 fixture 且满足 OD-10）；TASK-22 门槛测试 |
| G2 | 自定义分类必须绑定合法标准层字段和显式回填映射 | 11、13、14 | TASK-11 校验；TASK-13 写入拒绝非法分类；TASK-14 运行时 |
| G3 | OIDC 未初始化不能进登录流程，配置不写文件 | 01、19、20、21 | TASK-01 严格配置解码；TASK-20 登录守卫；TASK-22 |
| G4 | 原文与完整上游响应默认不写入审计表 | 03、16、18 | TASK-03 schema lint；TASK-18 哨兵字符串测试；TASK-22 |
| G5 | 规则更新失败不替换当前快照 | 09、10、13 | TASK-10 集成测试；TASK-22 |
| G6 | 插件正确解析并返回原协议格式，fixture 覆盖类型字段与原协议一致 | 05、06、07、08、12、18 | TASK-07/08 fixture 黄金测试；TASK-18 端到端；TASK-22 |

TASK-22 为每个门槛建立一个同名子测试，只引用/串联下层测试，不另造弱断言。

### 5.7 信息缺口登记（"待研究"，按 AGENTS.md 要求显式保留）

在这些条目清除前，相关任务不得对性能、兼容性或省费率做对外承诺，实现者需在任务提交说明中指出所依赖的缺口。

| ID | 缺口 | 影响 |
| --- | --- | --- |
| I-01 | 两个协议在目标上游的**真实**请求/响应抓包缺失，所有 fixture 为 `doc-derived`；错误体（400/413/422、鉴权错误、限流）格式未完整核实 | 05、07、08、18；任何"字节级兼容"表述 |
| I-02 | **研究文档内部矛盾**：§2.1 称 OpenAI `predicate` 无 `confidence`，§2.2 和 §3.1 称有。需对照 OpenAI 官方文档/真实响应核实。**TASK-08 已按官方文档核实：`predicate` 无 `confidence`；Decisions `score` 是加权期望而非选中等级**（见研究文档勘误；**TASK-12 已修正 domain 语义标记与 ADR-0005 表述**，见 ADR-0005 附录 B）；真实响应仍未核实，I-02 保持开放 | 08、12；标准层 `binary.confidence` 保持可空 |
| I-03 | Decisions `input` 结构化输入的元数据键（需跳过的键）未穷举 | 08（抽取质量） |
| I-04 | System One `score` 等级数范围三处不一致（TypeSafe 1–10、百炼 2–255、共同子集 2–10） | 07、11、12 |
| I-05 | PostgreSQL 分区策略、TTL 清理、事件去重、队列满载可靠性 | 03、16；性能与可靠性承诺 |
| I-06 | 标准层映射（期望值→最高概率、置信度丢弃）对真实风控业务的影响未验证 | 12、14；业务效果承诺 |
| I-07 | 性能指标（P99 < 2 ms、热更新 < 500 ms）未在代表性规模基准下确认 | 09、10、22；不对外承诺 |
| I-08 | 上游认证、限流、错误格式的通用标准 | 15、18 |
| I-09 | 各调用方/上游部署对 `/v1/decisions` 的支持需按部署版本核查 | 文档措辞；不写入任何专用逻辑 |

---

## 6. 执行约定

### 6.1 SDD 调用

```text
spec=docs/specs/decision-audit-gateway.md
plan=docs/plans/phase-1-implementation.md
mode=strong-review     （默认；单审查模式需用户明示授权）
```

- 前置：PRE-00 已完成并冻结；工作区干净；当前在 `main` 或用户指定分支。
- 每个任务由独立实现代理完成并提交一个检查点提交，评审代理逐任务运行 `$code-review`（Standards + Spec 双轴）。
- 所有发现默认阻塞；豁免须用户在当次 run 明示。
- 任务清单中的复选框只更新状态与结果链接，不改验收条款。

### 6.2 提交与文档约定

- 提交信息为约定式提交：类型与 scope 用英文，说明用中文，例如 `feat(extract): 实现载荷文本抽取器`。
- 代码注释、文档、日志消息使用中文。
- 敏感原文不得出现在日志、审计、测试输出、fixture 的非脱敏部分。
- 涉及协议、数据模型、路由策略的代码变更，必须在同一任务内先更新对应的 spec/ADR/research 文档。

### 6.3 测试与验证约定（所有任务通用）

- Go：`gofmt -l .` 无输出；`go vet ./...`；`go test -race ./...`；表驱动 + testify 断言。涉及 PostgreSQL 的测试带 `//go:build integration`，用 `go test -tags integration ./...`，依赖 `DELENS_TEST_DATABASE_URL`，每个测试用独立 schema 或临时库隔离。
- 前端（TASK-02 起）：`npm run typecheck`、`npm run test`、`npm run build`。
- 架构测试（TASK-01 起）：import 方向违规即失败。
- 黄金测试文件放在包内 `testdata/`，更新需显式 `-update` 标志，并在评审中可见。
- Fuzz 测试用于解析/抽取入口；基准测试只提供脚手架，数值不入断言。
- 测试数据中的"敏感原文"使用固定哨兵字符串（如 `SENTINEL-RAW-7f3a`），用于验证其不会出现在审计和日志中。
- 任何对性能数字的断言只允许用于发现数量级退化（例如防止死循环），不得写成对外指标。

### 6.4 Definition of Done（每个任务）

1. 验收条款全部有自动化测试覆盖，红绿重构留痕于提交历史。
2. 目标测试、`go vet`、`gofmt` 通过；涉及前端时前端三项通过。
3. 受影响文档已更新（或明确说明无需更新）。
4. 评审（Standards + Spec）无未豁免发现。
5. 任务检查点提交存在，复选框已勾选并回填提交链接。

---

## 7. 风险登记

| 风险 | 影响 | 缓解 |
| --- | --- | --- |
| 无真实抓包，fixture 与真实上游不一致 | 短路返回错误结构 | `provenance` 强制记录；`fixtures.min_level` 可升级；文档不承诺字节级兼容；阶段二抓包后补 `captured` |
| 短路安全值极性错误 | 漏检高风险请求 | OD-03：无档案不短路；盲测采样保留召回评估 |
| 白名单被拼接绕过 | 规则失效 | OD-09 区间豁免；测试覆盖"白名单+恶意词"拼接 |
| 初始化入口被抢占 | 恶意 IdP 成为管理员 | OD-13 一次性初始化令牌 |
| 热更新通知丢失（NOTIFY 不保证重连期间送达） | 实例快照陈旧 | TASK-10：重连后全量重载 + 周期对账 |
| GORM 与 pgx 连接数叠加 | 超出 PG 连接上限 | TASK-03 配置化连接预算并文档化；LISTEN 使用独立单连接 |
| 审计队列满载 | 事件丢失 | TASK-16 两级保留（长期事件优先）、丢弃计数告警；可靠性承诺待研究 |
| 分区表后续改造 | 迁移成本 | OD-12 先声明分区父表 + default 分区 |
| 任务间接口频繁变化 | 返工 | 先冻结 TASK-06 接口；`adaptertest` 套件作为契约；下游回流表见 5.3 |
| 单个任务过大导致评审失焦 | 质量下降 | 06、07、08、12、14、17、18 各自限定"一个可观察行为"，超出时先在任务内拆提交，不拆台账 |
| 前后端联调缺少端到端工具 | 前端缺陷漏检 | 阶段一仅 Vitest + 手工冒烟；Playwright 放入阶段二 |

---

## 8. 任务块

> 约定：每个任务块的 `Dependencies` 即第 5.2 节的直接依赖；`Notes` 为附加说明，不属于 SDD 必需字段。验收条款一律写成可观察行为。"PRE-00 决议"列出该任务所依赖的 OD；决议改变默认值时，须在 v1.0 回写本任务块。

## Task TASK-01: Go 模块骨架、配置模型、HTTP 入口与 CI

### Goal

建立可构建、可测试、可在 CI 运行的 Go 工程底座：模块、入口、严格的配置加载、Gin 引擎与基础中间件、优雅退出、架构（import 方向）测试与持续集成。

### Acceptance

- `go build ./...` 成功；`go run ./cmd/server serve` 启动并监听配置地址，`GET /healthz` 返回 200 JSON；`SIGINT/SIGTERM` 触发带超时的优雅退出。
- 配置仅来自环境变量与命令行标志（阶段一不引入配置文件格式依赖）；每个键有显式默认值和说明；未知的 `DELENS_*` 键输出告警，非法值导致启动失败并给出中文错误。
- 配置结构**不含任何 OIDC 字段**；加载器遇到名为 `DELENS_OIDC_*` 的环境变量时拒绝启动并说明"OIDC 配置只能通过初始化界面写入数据库"（G3）。
- 每个请求生成或接受合法 trace id（`X-Request-Id`，长度与字符集受限，非法值重新生成），写入上下文并回写响应头；访问日志（zap）含 trace id、方法、路径、状态码、耗时，**不含请求体与查询参数中的敏感值**。
- `readyz` 在无依赖时返回 200，并提供注册就绪检查的扩展点（TASK-03、TASK-10 接入）。
- 架构测试：违反 5.4 节 import 方向的代码使测试失败，并列出违规的包对。
- CI（GitHub Actions）在 PR/推送时运行 `gofmt` 检查、`go vet`、`go test -race ./...`；后续任务向该工作流追加前端与集成作业。
- 模块路径为 `github.com/EquentR/delens`；`go.mod` 的 `go` 指令以依赖链要求为准（实际为 1.26），并在 README 开发章节记录本地运行与测试命令。

### Dependencies

- 无

### Test seam

- `config.Load(env map[string]string, args []string) (Config, error)`：纯函数，表驱动覆盖默认值、非法值、禁用键。
- `server.New(cfg, deps) http.Handler`：用 `httptest` 断言 trace id、日志脱敏（使用 zap observer 捕获并断言不含哨兵字符串）、healthz/readyz。
- `archtest`：对 `go list -deps -json ./internal/...` 的输出断言方向规则，并含一个"故意违规"的子测试夹具证明测试能失败。

### Checklist

- [x] 红：先写 config、trace id、日志脱敏、架构测试的失败用例
- [x] 绿：实现 `go.mod`、`cmd/server`、`internal/config`、`internal/server`
- [x] 添加 `.github/workflows/ci.yml`
- [x] 更新 README 开发章节
- [x] 目标测试、`go vet`、`gofmt` 通过
- [x] 检查点提交（`feat(server): 建立 Go 工程骨架与 CI`）

### Notes

- 决议依赖：OD-15（依赖补充清单中无本任务新增项；Gin、zap、testify 已由 ADR-0006 确定）。
- 范围外：数据库、路由处理器。`/v1/*` 路由在 TASK-18 注册，本任务不预留空实现。

## Task TASK-02: Vue 3 前端骨架与静态资源嵌入

### Goal

建立 Vue 3 + Vite + Pinia + Headless UI 的前端工程骨架，并让 Go 二进制能内嵌或回退到占位页服务前端，满足"单二进制 + 静态资源内嵌或分离部署"。

### Acceptance

- `web/` 下 `npm ci`、`npm run typecheck`、`npm run test`、`npm run build` 全部成功；锁文件入库。
- 构建产物输出到 `internal/webui/assets`（**不得命名为 `dist`**，避免被 `.gitignore` 忽略）；`.gitignore` 调整后仅忽略构建产物、保留占位文件，使未构建前端时 `go build ./...` 仍成功。
- Go 侧：未构建前端时，访问 `/` 返回清晰的占位页；已构建时返回 `index.html`；非 API 的前端路由路径回退到 `index.html`；`/v1/*` 与 `/api/*` 未命中时返回 JSON 404，**绝不**回退到前端页面。
- 前端 `api/client.ts`：基于原生 `fetch`，统一处理 JSON、错误归一化（含服务端中文错误消息）、同源 Cookie（`credentials: 'same-origin'`）；不在 `localStorage`/`sessionStorage` 存放凭证。
- 开发体验：`npm run dev` 通过 Vite 代理访问本机 Go 服务，README 记录联调方法。
- CI 追加前端作业（typecheck、test、build）。

### Dependencies

- TASK-01

### Test seam

- Go：`webui.Handler()` 的 `httptest` 表驱动（路径 → 状态码/内容类型/回退行为）。
- 前端：Vitest 针对 `api/client.ts`（成功、4xx 错误归一化、网络错误、不使用 Web Storage）。

### Checklist

- [x] 红：先写 `webui` 处理器与 `api/client` 测试
- [x] 绿：初始化 `web/`（Vite、Vue 3、TypeScript、Pinia、Headless UI、vue-router、Vitest）
- [x] 实现 `internal/webui`（`go:embed` + 占位 + SPA 回退）并接入 `server`
- [x] 在 ADR-0006 追加附录记录 `vue-router`、TypeScript、Vitest、npm（OD-15）
- [x] CI 追加前端作业
- [x] 检查点提交（`feat(web): 建立前端骨架与静态资源嵌入`）

### Notes

- 决议依赖：OD-15。
- 范围外：任何业务页面（TASK-21）。

## Task TASK-03: PostgreSQL 连接、迁移框架与基线表

### Goal

建立 PostgreSQL 16+ 连接层（GORM 池 + 独立 pgx 监听连接的预算与配置）、goose 迁移框架，以及不依赖其他业务设计的基线表：审计事件、OIDC 配置、用户、会话。

### Acceptance

- `delens migrate up|down|status` 在空 PostgreSQL 16 上执行成功；`up` 后再 `up` 幂等；`down` 可逆回到空库；迁移文件嵌入二进制。
- 基线表：
  - `audit_events`：声明为 `created_at` RANGE 分区父表，仅 default 分区；主键含 `created_at`；列覆盖 trace id、协议、路由状态、路由原因码、命中规则 id 列表、分类 code 列表、自定义问题结果摘要（jsonb，字段受 schema 约束）、上游模型、延迟、是否降级、保留层级（长期/短期）。**不存在可存放原始文本或完整上游响应的列**（G4）。
  - `oidc_config`：单行约束（强制只有一行），含 issuer、client id、`secret_ciphertext`、`key_version`、redirect URI、租户/域约束、状态枚举、`config_epoch`、更新时间。
  - `users`（外部主体标识 + issuer 唯一、是否管理员、状态 pending/active/revoked）、`sessions`（令牌哈希、用户、创建/过期时间、`config_epoch`）。
- schema lint 测试：断言 `audit_events` 列名与类型不含 `raw_*`、`payload`、`body`、`response_text` 等黑名单语义，并断言所有文本类列都在允许清单内。
- 连接预算：配置项（GORM 池最大连接、监听专用连接数 1）有默认值，启动时若两者之和超过可配置的 `DELENS_DB_CONN_BUDGET` 则失败并给出中文说明；`readyz` 接入 DB 探活。
- 集成测试按 6.3 节方案运行（`DELENS_TEST_DATABASE_URL` + build tag `integration`），CI 追加 PostgreSQL 16 service container 作业；CI 中缺少该变量视为失败。
- 与"分区策略待研究"一致：不创建时间分区与 TTL 任务，迁移文件注释标明"阶段二、待研究"，且不对分区、清理、吞吐做任何对外承诺。

### Dependencies

- TASK-01

### Test seam

- `store.Open(cfg) (*Store, error)`、`migrate.Up/Down/Status(ctx, db)`：集成测试对真实 PG 断言表结构（查 `information_schema`）、幂等、回滚。
- schema lint：纯函数，输入列定义，输出违规列表，另有单元测试夹具证明违规会被捕获。

### Checklist

- [x] 红：迁移幂等/可逆、schema lint、连接预算校验的失败用例
- [x] 绿：实现 `internal/store`、goose 迁移、`migrate` 子命令
- [x] `docker-compose.dev.yml`（本地 PG16）与 README 说明
- [x] CI 追加集成测试作业
- [x] 在 ADR-0001 追加附录，记录审计表分区父表决议与待研究边界（OD-12）
- [x] 检查点提交（`feat(store): 建立 PostgreSQL 迁移与基线表`）

### Notes

- 决议依赖：OD-12。
- 规则表、分类表由各自任务（TASK-10、TASK-13）的迁移创建，避免本任务提前固化尚未确定的配置模型。

## Task TASK-04: 载荷文本抽取器

### Goal

实现与协议无关的递归文本抽取器：限制深度和扫描字节数，跳过协议元数据键，输出确定性的待审计文本与截断标志。

### Acceptance

- 输入为已解码的 JSON 树（`any`），选项含 `MaxDepth`（默认 16）、`MaxBytes`（默认 64 KiB）、`SkipKeys`（由协议插件传入）。
- 只抽取字符串值（对象键、数字、布尔、null 不抽取）；对象键按字典序遍历以保证输出确定；数组保持顺序；片段以换行分隔。
- 超过最大深度的子树不抽取，并设置 `DepthTruncated`；累计文本达到 `MaxBytes` 时停止扫描并设置 `ByteTruncated`；截断发生在 UTF-8 字符边界，输出始终为合法 UTF-8；不分配远超上限的内存。
- 命中 `SkipKeys` 的键，其整个值子树被跳过。
- 返回结果含 `Text`、`ScannedBytes`、`DepthTruncated`、`ByteTruncated`；截断标志由后续路由消费（OD-04：截断禁止短路）。
- 提供 `go test -fuzz` 目标（输出长度 ≤ `MaxBytes`、合法 UTF-8、不 panic）与 `Benchmark*` 脚手架（不含性能断言，I-07）。

### Dependencies

- TASK-01

### Test seam

- `extract.Extract(node any, opts Options) Result`：纯函数，表驱动覆盖嵌套对象/数组混合、深度边界（16 与 17）、字节边界（恰好、超 1 字节、多字节字符被截断处）、跳过键、空输入、超大数组、键顺序确定性。

### Checklist

- [x] 红：边界与确定性测试、fuzz 目标
- [x] 绿：实现 `internal/extract`
- [x] 基准脚手架（合成数据，标注合成）
- [x] 目标测试、`go vet` 通过
- [x] 检查点提交（`feat(extract): 实现载荷文本抽取器`）

### Notes

- 决议依赖：OD-04（截断标志的消费方式在 TASK-17 落地）。
- 范围外：键名扫描、数字/布尔扫描；协议元数据键清单由各插件提供。

## Task TASK-05: Fixture 框架与覆盖率注册表

### Goal

提供协议 fixture 的统一格式、加载、校验与覆盖率查询，使"只对有 fixture 的类型启用短路"（ADR-0002）成为可测试、可审计的机制；框架本身不含协议内容（内容由 TASK-07、TASK-08 提供）。

### Acceptance

- fixture 为 JSON 文件，字段至少含：`id`、`protocol`、`questionType`、`kind`（`request` / `response` / `error` / `safe_response`）、`status`（`verified` / `pending`）、`provenance`（`level`: `captured` | `doc-derived`、`sources`、`retrievedAt`、上游/版本说明）、`body`、`valueDomain`、`notes`。
- 加载器拒绝：未知字段、缺少 `provenance`、重复 `id`、`pending` 以外缺失必填字段的 fixture，并在错误中给出文件与字段路径。
- 注册表接口 `Coverage(protocol, questionType) -> {Covered bool, Level, FixtureIDs}`；`pending` fixture 不计入覆盖；`captured` 与 `doc-derived` 分别可查；支持 `MinLevel` 过滤（OD-10，默认 `doc-derived`）。
- 支持每个插件通过 `fs.FS`（`go:embed`）注册自己的 fixture 集合，不产生 import 环。
- 注册表提供 `HasSafeResponse(protocol, questionType, min)`：仅当存在已验证且满足最小等级的 `safe_response` fixture 时为真；它独立于 `Coverage`，不改变覆盖判定，供插件实现"安全响应仅在有已声明安全值且 fixture 覆盖时生成"（OD-03）。
- 覆盖率报告函数输出机器可读与可读文本两种形式，包含 `pending` 与 `doc-derived` 的明确标注，供 TASK-22 生成 `docs/research/fixture-coverage.md`。
- 框架自带一份仅用于自测的合成 fixture（置于 `testdata`，不进入运行时注册表）。

### Dependencies

- TASK-01

### Test seam

- `fixture.Load(fs.FS) (Set, error)` 与 `Registry.Coverage(...)`：表驱动覆盖各类非法输入、等级过滤、`pending` 排除、重复注册。

### Checklist

- [x] 红：非法 fixture、覆盖率语义、等级过滤的失败用例
- [x] 绿：实现 `internal/fixture`
- [x] 在 ADR-0002 追加附录说明 fixture 格式与出处等级（OD-10）
- [x] 检查点提交（`feat(fixture): 实现 fixture 框架与覆盖率注册表`）

### Notes

- 决议依赖：OD-08（错误体 fixture 的 `doc-derived` 约定）、OD-10。
- 范围外：针对具体协议的 fixture 内容与对插件的一致性运行器（TASK-06 `adaptertest`）。

## Task TASK-06: 标准载荷模型与协议插件接口（含一致性测试套件）

### Goal

定义核心与插件之间的唯一接缝：标准载荷、问题、答案与标准层结果的纯类型，`ProtocolAdapter` 接口，插件注册表，以及所有插件必须通过的一致性测试套件 `adaptertest`。

### Acceptance

- 在 `internal/domain` 定义：协议枚举、`ParsedRequest`（含 trace id、模型、待抽取载荷树、调用方问题列表、原始请求体引用、透传标志与原因）、`Question`（题号/name、顺序、标准问题类型 `binary|categorical|ordinal`、源类型、是否注入）、`StandardResult`（binary/categorical/ordinal/refusal，字段对应研究文档 §4.2，**仅数据，不含校验**）、路由状态与原因码枚举（按 OD-04）。
- 在 `internal/adapter` 定义接口（在 ADR-0004 的 Parse/Validate/Compose 基础上细化，须先更新 ADR-0004 附录）：解析、本协议跳过键清单、问题类型覆盖查询（基于 `fixture.Coverage`）、安全响应生成（仅限有档案与 fixture 的类型，OD-03）、注入渲染、上游响应解析（分离调用方答案与注入答案）、组装与剥离、协议风格错误体。
- 注册表按路径注册插件，重复路径或重复协议拒绝；核心代码只通过接口访问插件。
- `adaptertest` 套件对任意插件强制：超限请求体被拒；未知问题类型不可短路；注入题在组装后被剥离且顺序与题号不变；调用方答案按协议原序/原题号返回；trace id 校验；协议错误体形状稳定；透传原因被保留。
- 套件通过两个测试替身验证自身：一个合规的 `fakeadapter` 全部通过，一个故意违反（如泄漏注入题、乱序答案）的替身对应用例必然失败。
- `domain` 无任何外部依赖（5.4 节）。

### Dependencies

- TASK-01
- TASK-05

### Test seam

- `adaptertest.Run(t, adapter, cases)`：套件本身的契约测试；`adapter.Registry` 的单元测试。
- 公共接口：`adapter.ProtocolAdapter`（见 Goal）。

### Checklist

- [x] 先更新 ADR-0004 附录（接口细化）并同步 `CONTEXT.md` 新增术语
- [x] 红：`adaptertest` 对合规/违规替身的期望
- [x] 绿：实现 `internal/domain`、`internal/adapter`、`internal/adapter/adaptertest`
- [x] 评审重点：接口最小化，避免泄漏协议细节到核心
- [x] 检查点提交（`feat(adapter): 定义协议插件接口与一致性测试套件`）

### Notes

- 决议依赖：OD-03、OD-04、OD-05、OD-06、OD-08、OD-10。**关键路径任务，接口冻结后再启动 07、08。**
- 范围外：任一具体协议的行为、映射实现（TASK-12）、标准层校验（TASK-11）。

## Task TASK-07: System One 协议插件与 fixture

### Goal

实现 `POST /v1/systemone` 的协议插件：请求解析、载荷抽取接入、fixture（`noul`、`choice`、`score`）、安全响应、响应组装，并通过 `adaptertest`。映射器在 TASK-12 单独实现。

### Acceptance

- 解析：`model`、`state`（字符串/对象/数组）、`questions`（非空对象，**题数 ≤ 16**，题号由调用方指定）；解析器对顶层、题号表、各题对象拒绝重复键，字段名大小写敏感（与研究文档核实的参考实现校验行为一致）。
- 类型处理：`noul`、`choice`、`score` 进入可短路候选；`box`、图片字段、multipart、`stream: true`、超出已核实子集的结构（如 `score` 等级数在 2–10 之外，I-04）、未知类型 → 标记透传并带原因码（`UNSUPPORTED_FEATURE` 或 `UNKNOWN_QUESTION_TYPE`），**不报错、不注入**；无法解析为 JSON 的请求按 OD-08 本地拒绝。
- 抽取：从 `state` 抽取，跳过的元数据键清单由插件声明。
- Fixture 内容位于 `internal/adapters/systemone/testdata/fixtures/`：三种问题类型的请求/响应、值域（`noul` ∈ [0,1]；`choice` 的 `probabilities` 为对象；`score` 的 `probabilities`/`legend` 键为字符串索引）、安全响应、已知错误体；每个 fixture 记录出处链接与 `doc-derived`/`captured`；无法核实的（如错误体、`box`）标为 `pending`（I-01）。
- 响应组装：`model` 回显、`answers` 按题号、`usage` 字段；短路响应 `usage` 为零值；调用方答案不被注入题污染；注入题按键前缀剥离。
- 安全响应仅在问题有已声明的安全值（OD-03）且 fixture 覆盖时生成，否则 `CanBypass` 返回 `false` 并给出原因。
- `adaptertest` 全部通过；fixture 黄金测试：每个 `verified` 的 `response` fixture 经组装器往返后与原 JSON 语义相等（类型、键名、值域），不承诺字节级一致。

### Dependencies

- TASK-04
- TASK-05
- TASK-06

### Test seam

- 公共接口：`systemone.New(deps) adapter.ProtocolAdapter`；`adaptertest.Run`；fixture 黄金测试读取 `testdata/fixtures` 逐个验证。
- 针对解析：表驱动（合法、重复键、题数 16/17、未知类型、流式、`box`、非法 JSON）。

### Checklist

- [x] 红：解析边界、透传分类、fixture 黄金测试
- [x] 绿：实现 `internal/adapters/systemone`
- [x] 编写 fixture 并记录出处与等级；标注未核实项为 `pending`
- [x] 更新规格 §3.1 的已覆盖/未覆盖范围表述（仅事实性补充）
- [x] `adaptertest` 通过；目标测试与 `go vet` 通过
- [x] 检查点提交（`feat(systemone): 实现 System One 协议插件与 fixture`）

### Notes

- 决议依赖：OD-03、OD-04、OD-05、OD-08、OD-10；信息缺口 I-01、I-04。
- 实现前须重新核对 TypeSafe OpenAPI 的错误 schema（`https://api.typesafe.ai/openapi.json`），无法确定则保持 `pending`，不编造错误体。

## Task TASK-08: Decisions 协议插件与 fixture

### Goal

实现 `POST /v1/decisions` 的协议插件：请求解析、载荷抽取接入、fixture（`predicate`、`choice`、`score`）、安全响应、响应组装（有序答案、`refusal`、`usage` 细项），并通过 `adaptertest`。

### Acceptance

- 解析：`model`、`input`（字符串或结构化消息/调用记录）、`questions` 有序数组（1–400）；可选字段（`prompt_cache_key`、`prompt_cache_options`、`safety_identifier`、`name`）保留并透传；`choice.value` 支持字符串与布尔，`score.levels` 含 `label`/`description` 并保持顺序。
- 类型处理：`predicate`、`choice`、`score` 进入可短路候选；其他类型、未知结构 → 透传并带原因码，不注入；非法 JSON 按 OD-08 本地拒绝。
- 抽取：从 `input` 抽取；元数据键（角色、类型、ID、调用记录标识等）由插件声明；键清单未穷举的缺口（I-03）在代码注释与 fixture `notes` 中标明。
- Fixture 位于 `internal/adapters/decisions/testdata/fixtures/`，按 OpenAI 官方文档示例构建并标 `doc-derived`；其中 `predicate` 响应是否含 `confidence` 须按官方文档/真实响应核实，**研究文档存在矛盾（I-02）**，未核实则 fixture 标 `pending` 且映射保持 `confidence` 可空。
- 响应组装：`answers` 按调用方原题序；`name` 可为 `null` 的处理与请求一致；单题 `type: "refusal"` 对调用方题原样保留；`usage` 含 `input_tokens`、`output_tokens`、`total_tokens` 及缓存/推理细项透传；短路响应 `usage` 为零值。
- 注入题（`name` 前缀 `__delens_`）追加于题序末尾，组装响应时按末尾位置与 `name` 剥离，调用方答案的顺序与数量不变。
- `adaptertest` 全部通过；fixture 黄金测试同 TASK-07。

### Dependencies

- TASK-04
- TASK-05
- TASK-06

### Test seam

- 公共接口：`decisions.New(deps) adapter.ProtocolAdapter`；`adaptertest.Run`；fixture 黄金测试。
- 表驱动：题数边界（1、400、401、0）、布尔选项、`refusal`、可选字段透传、非法结构。

### Checklist

- [x] 红：解析边界、有序响应、`refusal`、注入剥离测试
- [x] 绿：实现 `internal/adapters/decisions`
- [x] 编写 fixture 并记录出处与等级；`predicate.confidence` 待核实标记
- [x] 更新规格 §3.2 的已覆盖/未覆盖范围（事实性补充）
- [x] `adaptertest` 通过；目标测试与 `go vet` 通过
- [x] 检查点提交（`feat(decisions): 实现 Decisions 协议插件与 fixture`）

### Notes

- 决议依赖：OD-03、OD-04、OD-05、OD-06、OD-08、OD-10；信息缺口 I-01、I-02、I-03。
- 文档与代码措辞使用"决策上游""协议适配"等通用术语，不绑定特定调用方或上游；对 `/v1/decisions` 的部署版本差异不写入专用逻辑（I-09）。

## Task TASK-09: 不可变规则快照与匹配器

### Goal

实现规则定义、候选快照的构建与校验、白名单/关键词/RE2 正则匹配，以及原子指针持有者。本任务不接触数据库。

### Acceptance

- 规则种类：`allow`（白名单）、`keyword`、`regex`；字段含 `id`、`pattern`、启用状态、可选关联分类 code、优先级。
- `Build(defs)` 返回不可变快照；非法规则（空模式、超长模式、正则无法用 `regexp` RE2 编译、重复 id）使**整个候选构建失败**并返回全部错误列表；构建失败不产生可用快照。
- 匹配：对给定文本返回 `Hit`、命中规则 id 列表、关联分类 code 列表；关键词匹配做 Unicode 简单大小写折叠（OD-09）；白名单为**区间豁免**——只有当关键词/正则命中区间被某个白名单区间完全覆盖时才豁免该命中；命中白名单本身不代表整体放行；规则间顺序与优先级确定。
- 结果只含规则 id/分类 code/区间偏移，**不含原文片段**。
- 快照构建后无导出可变状态；`Holder` 使用原子指针（`atomic.Pointer`）暴露 `Load()` 与 `TryReplace(candidate)`；`TryReplace` 仅在候选有效时替换，失败保持旧快照不变（G5）；`-race` 下并发匹配与替换无数据竞争。
- `snapshot.Snapshot` 不导出规则匹配器，只暴露 `Match(text)`，并以类型别名 `snapshot.MatchResult` 返回结果，使 `router`、`gateway` 无需 import `rules`（5.4 节）；TASK-13 在同一快照中加入分类索引并同时放宽 archtest 中 snapshot 对 risk 的依赖。
- 快照携带 `Version` 与构建时间；`Holder` 提供"尚无有效快照"状态，供就绪检查使用。
- 提供基准脚手架（线性扫描，合成数据，I-07）；不引入第三方匹配库（OD-15）。

### Dependencies

- TASK-01

### Test seam

- `rules.Build(defs) (*Matcher, []BuildError)`、`Matcher.Match(text) Result`、`snapshot.Holder`：表驱动覆盖空规则、重叠命中、白名单区间豁免与"白名单词 + 恶意词拼接不豁免"、大小写折叠、非法正则、并发（`-race`）、失败不替换。

### Checklist

- [x] 红：区间豁免与拼接攻击、原子替换失败保旧、并发测试
- [x] 绿：实现 `internal/rules`、`internal/snapshot`（仅组合 rules，见 5.4）
- [x] 基准脚手架
- [x] 规格 §2.4 补充白名单语义（若 PRE-00 已写则核对一致）
- [x] 检查点提交（`feat(rules): 实现不可变规则快照与匹配器`）

### Notes

- 决议依赖：OD-09、OD-15；信息缺口 I-07。
- 预期 TASK-13 扩展 `snapshot` 加入 `risk` 分类索引；本任务的结构体需保留扩展点但不引入 `risk` 依赖。

## Task TASK-10: 规则持久化与 LISTEN/NOTIFY 热更新

### Goal

规则写入 PostgreSQL，变更通过 `pg_notify` 通知各实例，监听 goroutine 构建新快照并原子替换；监听断线可恢复，失败不影响现有快照。

### Acceptance

- 迁移新增规则表（含版本/更新时间）；仓库层写规则时在**同一事务内**调用 `pg_notify`，通知载荷只含变更范围与版本，不含规则内容；规则校验在写入时执行，非法规则拒绝写入。
- 监听器使用独立 `pgx.Conn`（不占用 GORM 池，ADR-0006）：启动时先全量加载并构建快照；收到通知后（支持短时合并）重新加载、构建、校验、`TryReplace`。
- 失败行为（G5）：数据库不可读、规则非法、构建失败均记录中文告警并**保持当前快照**；不会出现半新半旧状态。
- 恢复：监听连接断开后指数退避重连；**重连成功后执行一次全量重载**（NOTIFY 在断线期间不保证送达）；另有可配置周期的对账重载作为兜底。
- 启动时若无法构建首个有效快照，`readyz` 返回未就绪（503）并说明原因，网关不得在无快照时放行请求（TASK-18 消费该状态）。
- 多实例：两个实例共享同一库，一个实例的写入使另一个实例快照更新（集成测试）。
- 热更新延迟在集成测试中被记录（日志/测试输出），仅对"秒级以上卡死"设宽松上限断言，**不作为性能承诺**（I-07）。

### Dependencies

- TASK-03
- TASK-09

### Test seam

- `rules.Store.Save(ctx, defs)`、`reload.Listener.Run(ctx)`：集成测试（`integration` 标签）对真实 PG：写入→快照替换、非法规则不替换、监听断线（终止后端连接）后恢复并重载、两实例同步。
- 单元：通知合并与退避逻辑使用可注入时钟。

### Checklist

- [x] 红：热更新成功/失败保旧/断线恢复/多实例的集成用例
- [x] 绿：规则表迁移、仓库、监听器、就绪检查接入
- [x] 文档：更新规格 §8 关于热更新实现细节（不改指标）
- [x] 检查点提交（`feat(rules): 实现规则持久化与 LISTEN/NOTIFY 热更新`）

### Notes

- 决议依赖：OD-12；信息缺口 I-05、I-07。
- 范围外：规则管理 API/UI（阶段二）；规则导入见 TASK-13。

## Task TASK-11: 通用风险标准层、分类定义与配置校验

### Goal

实现 `internal/risk`：自定义分类模型（含协议中立问题定义与显式回填映射）、校验规则、标准层结果辅助函数，以及"校验失败的分类不进入快照"的索引构建。

### Acceptance

- 问题档案模型与校验（ADR-0007 第 2 条）：按协议、题号/`name`（可附加类型约束）精确匹配，声明标准层表示的安全值；安全值必须符合所声明标准类型的值域，档案之间匹配条件不得冲突。
- 分类字段：`code`（正则 `^[a-z][a-z0-9_]{1,62}$`、唯一）、名称、判定标准、启用状态、优先级、降级策略（`open`/`close`）、标准问题类型（`binary|categorical|ordinal`）、协议中立问题定义（OD-02）、可选逐协议覆盖、显式回填映射（OD-01）。
- 校验（逐项有独立错误码与中文消息，含字段路径）：标准类型合法；ordinal 等级数在 2–10（OD-11）且所有协议覆盖的等级数一致；categorical 选项非空、≤255、序列化后键唯一（布尔 `true` 与字符串 `"true"` 冲突被拒绝）；回填映射必须存在且合法（触发阈值在值域内；高风险/安全值模板符合标准类型的值域；目标问题选择器格式合法）；缺少回填映射的分类被拒绝（G2）。
- `BuildIndex(categories) (Index, Report)`：校验失败的分类**不进入索引**，`Report` 列出被排除分类及全部问题；其余分类不受影响；索引按优先级稳定排序。
- 标准层辅助函数：`Argmax`（并列取较高等级，OD-11）、`ExpectedValue`、概率归一化/容差检查（1e-3）、选项键序列化；`StandardResult` 的 JSON 序列化稳定（黄金测试）。
- `risk` 仅依赖 `domain`，不 import 任何插件。

### Dependencies

- TASK-06

### Test seam

- `risk.ValidateCategory(c) []Issue`、`risk.BuildIndex(cats)`、辅助函数：表驱动与黄金测试；属性测试：随机合法分类经序列化/反序列化往返不变。

### Checklist

- [x] 先在 spec §4.1 与 `CONTEXT.md` 确认回填映射与中立问题定义的表述一致（PRE-00 已写则核对）
- [x] 红：校验矩阵（每个错误码一个用例）、索引排除、辅助函数
- [x] 绿：实现 `internal/risk`
- [x] 检查点提交（`feat(risk): 实现通用风险标准层与分类校验`）

### Notes

- 决议依赖：OD-01、OD-02、OD-11；信息缺口 I-04、I-06。
- 范围外：协议映射（TASK-12）、持久化（TASK-13）、注入与回填执行（TASK-14）。

## Task TASK-12: 协议映射器（入映射与出映射）

### Goal

在两个协议插件内实现 `noul/predicate → binary`、`choice → categorical`、`score → ordinal` 的双向映射，落实 ADR-0005 的三个业务决策，并用跨协议往返测试固定语义与已知有损点。

### Acceptance

- 入映射（协议答案 → `StandardResult`）：
  - `noul`：`confidence` 为 `null`（ADR-0005 决策 1）；`predicate`：保留上游 `confidence`（可空，I-02）。
  - `choice`：System One 概率对象与 Decisions 概率数组统一为对象，布尔选项序列化为字符串并记录原始类型与顺序（`sourceChoices`）。
  - `score`：以概率分布为权威表示；两个协议的 `score` 字段都是各等级索引的概率加权期望（`sourceScoreSemantics` 恒为 `expected_value`），入映射保留上游报告的原值，选中等级需要时由 `Argmax`（并列取较高）从分布导出；记录 `levelCount`。（原表述"Decisions 的整型选中值直接使用"与官方文档不符，已按 ADR-0005 附录 B 订正：官方指南示例 `score: 1.1` = 0.1×0 + 0.7×1 + 0.2×2。）
- 出映射（`StandardResult` → 协议答案，插件包内导出函数 `FromStandard`）：`binary` 输出 System One `noul` 或 Decisions `predicate`（两者都丢弃置信度）；`categorical` 以目标请求的选项定义为准组装数组或对象，并恢复布尔原始类型；`ordinal` 在两个协议上都用分布计算加权期望作为 `score`（保留 `legend`/`label`），Decisions 的 `probabilities` 为 `{value,label,probability}` 数组。（原表述"输出 Decisions 时输出整型选中值与 `scores` 数组"与官方文档不符，已订正，同上。）
- 运行时等级数与请求等级数不一致、概率缺失/和超容差、选项值不在请求选项集合内 → 返回类型化的 `ErrMalformedAnswer`（由调用方当作该分类的上游失败处理，TASK-14）。
- 往返矩阵测试：System One → 标准层 → Decisions → 标准层 → System One，断言可保留的信息（分布、标签、选项集、布尔类型）不变，并用显式用例固定**有损点**（期望值 → 选中值、置信度丢弃），避免静默变化（I-06）。
- 单元与黄金测试使用 TASK-07、TASK-08 的 `verified` fixture 作为输入。

### Dependencies

- TASK-07
- TASK-08
- TASK-11

### Test seam

- 公共函数：各插件的 `ToStandard(req, question, answer)`（接口方法）、`FromStandard(req, question, result)`（插件包级函数，非接口方法；接口的 `Render` 面向 `StandardValue` 安全值模板）；跨协议往返测试位于 `internal/adapters` 的外部测试包，同时引入两个插件（唯一允许的跨插件位置）。

### Checklist

- [x] 红：入/出映射矩阵与有损点用例、malformed 用例
- [x] 绿：`systemone/mapper.go`、`decisions/mapper.go`
- [x] 更新 `docs/research/universal-risk-standard-layer-analysis.md` §6.3，标记已确认项并保留 I-02、I-06 待研究
- [x] 检查点提交（`feat(adapters): 实现协议到标准层的双向映射`，`67582c7`）

### Notes

- 决议依赖：OD-11；信息缺口 I-02、I-04、I-06。
- 范围外：等级缩放映射（后续版本，ADR-0005）。

## Task TASK-13: 自定义分类持久化、快照集成与配置导入

### Goal

分类写入 PostgreSQL（含校验与通知），热更新链路纳入分类索引，并提供 CLI 配置导入/导出作为阶段一的配置入口。

### Acceptance

- 迁移新增分类表（`code` 唯一、启用状态、优先级、降级策略、标准类型、问题定义与回填映射的 jsonb、版本/更新时间）；仓库提供创建/更新/列出/获取/删除，写入事务内校验并 `pg_notify`。
- **写入时**拒绝非法分类并返回 `Report`；**加载时**对库中已有的非法分类（例如校验规则升级后）排除出快照并记录告警，其余分类继续生效（规格 §4.1）。
- `snapshot` 扩展：快照同时包含规则匹配器和 `risk.Index`；热更新监听器同时覆盖规则与分类变更；规则或分类任何一方构建失败整体不替换（G5）。
- 问题档案与规则、分类一同持久化、校验、纳入快照，并受热更新覆盖。
- CLI（ADR-0008）：`delens config import <file.json>`（校验 → 事务写入 → 通知）、`delens config export`；导入文件含规则、分类与问题档案；校验失败时不写入任何内容并输出全部问题；导入内容不得包含密钥/原文字段。
- 不开放未鉴权 HTTP 写接口（OD-14）；管理 API 和 UI 属阶段二。

### Dependencies

- TASK-03
- TASK-10
- TASK-11

### Test seam

- `categories.Store`、`config import` 子命令：集成测试覆盖写入拒绝非法分类、加载时排除非法分类、导入原子性（部分非法则全部回滚）、两实例同步分类变更。

### Checklist

- [x] 红：写入拒绝、加载排除、导入原子性、快照同时更新的集成用例
- [x] 绿：分类迁移与仓库、`snapshot` 扩展、`config` 子命令
- [x] 文档：README 增加导入示例（使用占位数据，不含真实凭证）
- [x] 检查点提交（`feat(config): 持久化自定义分类并支持配置导入`，`b538e6d`）

### Notes

- 决议依赖：OD-01、OD-02、OD-14。
- 范围外：分类管理 UI 与审计检索。

## Task TASK-14: 问题注入、上游结果解析与回填应用

### Goal

实现 `internal/custom`：把启用的分类渲染为协议问题并注入请求，解析上游响应，将注入题答案经映射器入标准层、按回填映射修改调用方答案，并剥离注入题。

### Acceptance

- 注入：对 `HIT_UPSTREAM` 与 `MISS_SAMPLED_UPSTREAM`（OD-05）注入所有启用分类，按优先级排序追加到题序末尾；System One 键与 Decisions `name` 使用 `__delens_<code>` 命名空间；调用方已占用该前缀 → 整请求透传、不注入（TASK-07/08 已标记 `UNSUPPORTED_FEATURE`）。
- 预算：System One 总题数 ≤ 16、Decisions ≤ 400；超出按优先级截断，被跳过的分类记录到结果（`INJECTION_SKIPPED` + 原因），后续写入审计并按长期事件保留（OD-05）。
- 结果解析：通过插件分离调用方答案与注入答案；注入答案经 TASK-12 映射为 `StandardResult`；`ErrMalformedAnswer` 或注入题缺失 → 按该分类降级策略处理：`open` 视为未触发，`close` 视为触发并采用高风险模板（OD-06），并记录降级原因。
- 回填：按分类的回填映射评估触发条件（标准层概率/等级阈值），触发时用目标协议渲染后的模板覆盖调用方指定问题的答案；未触发时调用方答案**逐字不变**；回填只能作用于调用方的问题，不得写入注入题或不存在的题号（G2、规格 §4.1）。
- 输出：每个分类的结果摘要（code、标准类型、关键数值、是否触发、是否降级）供审计使用，**不含原文**；返回组装后的响应字节交由网关返回。
- 在 System One 与 Decisions 两个协议上均有端到端黄金测试（上游响应使用 `verified` fixture 构造）。

### Dependencies

- TASK-12
- TASK-13

### Test seam

- `custom.Plan(adapter, parsed, index) (Plan)`、`custom.Resolve(adapter, plan, upstreamBody) (Outcome, error)`：纯函数，不依赖网络；表驱动覆盖：无分类、单分类触发/未触发、多分类冲突回填、预算截断、注入题缺失、malformed、`refusal`（OD-06）。

### Checklist

- [x] 红：注入顺序/命名空间、预算截断、触发/未触发、降级、回填边界的黄金与表驱动用例
- [x] 绿：实现 `internal/custom`
- [x] 规格 §2.5–§2.6 补充注入与剥离规则（PRE-00 已写则核对：规格 §2 步骤 5–6 与 §4.2 已描述注入范围与剥离规则，与实现一致，无需修改）
- [ ] 检查点提交（`feat(custom): 实现问题注入、结果解析与回填`）

### Notes

- 决议依赖：OD-01、OD-05、OD-06；信息缺口 I-06。
- 范围外：上游网络调用（TASK-15）、路由决策（TASK-17）。

## Task TASK-15: 决策上游客户端（单端点）

### Goal

提供每协议单端点的决策上游 HTTP 客户端，含超时、响应上限和错误分类，作为路由降级的唯一输入来源。

### Acceptance

- 配置：每协议上游基础 URL、API 凭证（来自环境变量，不写入审计/日志）、请求超时、响应体上限（默认值显式记录为实现选择，参考研究文档核实的上游网关行为，但不作承诺）。
- 认证与头：以上游凭证设置 `Authorization`，保留 `Content-Type`，丢弃逐跳头与调用方的 `Authorization`；传递 trace id。
- 错误分类（类型化，TASK-17 按此降级）：`Timeout`、`Network`、`UpstreamStatus5xx/429`（可降级）、`UpstreamStatus4xx`（调用方错误，响应**原样回传**，不降级）、`UpstreamAuth`（401/403：DeLens 自身凭证问题，按可降级处理并告警）、`Oversize`、`NotJSON`。
- 成功响应返回状态码、头（白名单透传）、体字节；不重试（阶段二）。
- 日志与错误消息不含上游响应体与请求体；错误字符串经脱敏。
- 阶段一不做运行时协议桥接：上游协议与调用协议一致（OD-07）。

### Dependencies

- TASK-01
- TASK-06

### Test seam

- `upstream.Client.Do(ctx, protocol, body, meta) (Response, error)`：对 `httptest.Server` 的表驱动：成功、超时、慢响应、超大响应、5xx、429、4xx 回传、非 JSON、连接拒绝、凭证头断言、日志不含哨兵字符串。

### Checklist

- [x] 红：错误分类矩阵与脱敏用例
- [x] 绿：实现 `internal/upstream`
- [x] 文档：记录阶段一上游约束与待研究项（I-08）
- [x] 检查点提交（`feat(upstream): 实现决策上游客户端`）

### Notes

- 决议依赖：OD-07；信息缺口 I-08。
- 范围外：多端点健康检查、轮询、重试、熔断。

## Task TASK-16: 审计事件模型、有界队列与最小写入器

### Goal

定义不含原文的审计事件、保留层级、有界队列（满载时优先保留命中/拦截/降级事件）与最小批量写入器，保证主链路永不被审计阻塞。

### Acceptance

- `audit.Event` 为强类型结构，字段对应 TASK-03 的 `audit_events` 列；**不含任何自由文本/任意 map 字段**；序列化白名单黄金测试：事件 JSON 键集合固定，新增字段会使测试失败从而强制评审（G4）。
- 保留层级推导：命中、拦截、关键降级事件 → 长期；普通放行、盲测采样 → 短期；被跳过的分类（`INJECTION_SKIPPED`）→ 长期。
- 队列：`Emit` 非阻塞；两级有界队列（长期、短期）；满载时短期事件先被丢弃，长期事件在短期队列有空间可腾挪时优先保留；丢弃数量按层级计数并以中文日志告警；写入器停滞时 `Emit` 仍在微秒级返回（测试以数量级而非绝对数值断言）。
- 写入器：后台 goroutine 按批量大小/间隔写入 GORM；数据库失败有限次退避重试，仍失败则丢弃并计数；关闭时在期限内排空队列。
- 可靠性、去重、分区与 TTL 属阶段二/待研究（I-05），本任务不作承诺；文档中如实说明"尽力而为"。
- 写入集成测试：真实 PG 中落库的事件列值与事件字段一致，且哨兵字符串不会出现在任何列。

### Dependencies

- TASK-03
- TASK-06

### Test seam

- `audit.Recorder.Emit(Event)`、`audit.Queue` 的满载策略（可注入的写入器替身）、`audit.Writer`（集成测试）。

### Checklist

- [x] 红：序列化白名单、满载保留策略、非阻塞、排空关闭的用例
- [x] 绿：实现 `internal/audit`
- [x] 文档：规格 §6 补充事件字段与保留层级的最终列表
- [x] 检查点提交（`feat(audit): 实现审计事件与有界队列`）

### Notes

- 决议依赖：OD-04（原因码）、OD-05（跳过分类事件）、OD-12。
- 范围外：分区创建、TTL 清理、批量调优、受控取证（规格 §6，后续）。

## Task TASK-17: 四态（五态）路由决策与降级策略

### Goal

实现与 HTTP 无关的路由引擎：基于规则匹配结果、采样、插件的 fixture 覆盖与请求标志，决定路由状态、是否注入、是否调用上游，并在上游失败时按分类策略降级。

### Acceptance

- 决策输入：`MatchResult`、抽取截断标志、请求透传标志/原因、插件覆盖报告（含 `fixtures.min_level`，OD-10）、`Sampler`（采样率 ∈ [0,1]，可注入随机源）、快照状态。
- 决策规则（表驱动覆盖全组合）：
  - 规则命中 → `HIT_UPSTREAM`；命中优先于采样。
  - 规则未命中且采样命中 → `MISS_SAMPLED_UPSTREAM`。
  - 规则未命中、未采样、所有问题类型有已验证 fixture 且每题有已声明的安全值（OD-03）且抽取未截断 → `MISS_BYPASS`。
  - 规则未命中、未采样、但存在不可短路原因（未知类型、安全值未声明、抽取截断、不支持特性、无法解析）→ `MISS_FORWARD`，并写入对应原因码（OD-04）。
  - 上游失败 → `UPSTREAM_FALLBACK`。
- 属性测试：对随机问题类型/覆盖组合，`MISS_BYPASS ⇒ 全部类型已覆盖且满足最小等级且无截断`；任一反例即失败（G1）。
- 降级（OD-06）：聚合注入分类与命中规则关联分类的策略，任一 `close` → `close`，否则 `open`；无关联分类时取全局默认。`open` 返回协议安全响应（缺档案则返回协议错误），`close` 返回协议风格 5xx；上游 4xx 回传调用方，不降级。
- 采样器统计与路由状态计数可被读取（原子计数，不作为对外指标）。
- 无快照时返回"未就绪"决策，网关据此返回 503 而不是放行（对接 TASK-10）。
- 路由引擎不 import Gin、不 import 任何 `adapters/*` 包；分类策略通过消费方定义的小接口获取。

### Dependencies

- TASK-06
- TASK-09
- TASK-15
- TASK-16

### Test seam

- `router.Decide(in Inputs) Decision`（纯函数）与 `router.Router.Handle(ctx, req, deps) (Outcome)`（以 fake 插件、fake 上游、fake 采样器编排）：全组合表驱动、属性测试、降级矩阵测试、不依赖网络和数据库。

### Checklist

- [x] 红：组合表、属性测试、降级矩阵
- [x] 绿：实现 `internal/router`
- [x] 规格 §4.2 补充第五态与原因码（PRE-00 已写则核对）
- [x] 检查点提交（`feat(router): 实现路由决策与降级`，`fa4211b`）

### Notes

- 决议依赖：OD-03、OD-04、OD-06、OD-10。**关键约束：任何情况下不得对未经验证的类型生成短路。**
- 范围外：HTTP 处理、注入/回填执行（TASK-14）、多端点轮询。

## Task TASK-18: 网关端到端装配

### Goal

把 `POST /v1/systemone` 与 `POST /v1/decisions` 的完整流程装配起来：解析、抽取、匹配、路由、注入、上游调用、结果处理、降级、审计。

### Acceptance

- 路由 `POST /v1/systemone`、`POST /v1/decisions` 按路径选择插件，请求体大小受限，响应使用原协议格式；非 POST、非法 `Content-Type` 返回协议风格错误；未就绪（无快照）返回 503。
- 场景矩阵（每个协议各一套，使用 `httptest` 假上游，不使用真实凭证与真实上游）：
  1. 规则命中 → 调用上游，注入题被剥离，触发回填时调用方答案被覆盖，未触发时与上游答案逐字一致。
  2. 规则未命中、未采样、全部类型已验证且有档案 → **不调用上游**，返回安全响应，`usage` 为零值。
  3. 规则未命中、未采样、含未知类型 → 转发上游，路由 `MISS_FORWARD`。
  4. 盲测采样命中 → 调用上游且注入分类。
  5. 上游超时/5xx → 按分类策略 Fail-Open/Fail-Close，路由 `UPSTREAM_FALLBACK`；上游 4xx → 回传。
  6. 请求含不支持特性（图片/`box`/流式等）→ 原样透传，不注入。
- 每个请求产生一个审计事件，事件字段与路由结果一致；**哨兵测试**：请求与上游响应中植入哨兵字符串，断言它不出现在审计事件序列化结果、PG 审计表所有列和 zap 日志中（G4）。
- 并发与热更新：`-race` 下并发请求同时进行快照替换（含分类变更），无数据竞争，响应在替换前后分别符合旧/新快照。
- 集成测试：PG + 假上游 + 真实监听器，从 `config import` 写入规则/分类到网关行为改变的完整链路。
- 路由、响应中的额外调试头默认不输出；不对字节级兼容、性能、省费率做任何声明。

### Dependencies

- TASK-07
- TASK-08
- TASK-10
- TASK-14
- TASK-17

### Test seam

- `gateway.New(deps) http.Handler`：以 `httptest` + 假上游 + 内存/PG 依赖；场景矩阵表驱动；哨兵测试；竞态测试。

### Checklist

- [x] 红：六类场景 × 两协议的失败用例，哨兵与竞态测试
- [x] 绿：实现 `internal/gateway`，并在 `server` 注册路由
- [x] 提交前运行 `go test -race -tags integration ./...`
- [x] 更新 README 的"已支持/未支持范围"事实表述
- [ ] 检查点提交（`feat(gateway): 装配决策网关端到端流程`）

### Notes

- 决议依赖：OD-03、OD-04、OD-05、OD-06、OD-07、OD-08。信息缺口 I-01、I-08。

## Task TASK-19: OIDC 配置存储与一次性初始化后端

### Goal

实现未初始化时唯一开放的初始化后端：一次性初始化令牌、OIDC 配置加密存储、discovery 校验、授权码流程的回调校验，初始化完成后关闭入口。

### Acceptance

- 状态机：`uninitialized → configured_unverified → active`（存于 `oidc_config`）；仅在 `uninitialized`/`configured_unverified` 允许初始化接口；`active` 后初始化接口返回 404；并发初始化请求只有一个成功（行级锁/CAS，测试并发）。
- 初始化令牌（OD-13）：首次启动生成，仅在启动日志打印一次，库中存哈希；初始化接口必须携带正确令牌；错误令牌受限速；令牌在初始化完成后作废。
- 接口：`GET /api/init/status`（返回阶段，不含敏感信息）、`POST /api/init/oidc`（issuer、client id、client secret、redirect URI、租户/域约束）。client secret **只写不读**：任何响应、日志、错误信息都不回显。
- 校验：issuer 必须为 HTTPS（本机开发环境可经显式开关放宽）；discovery 文档的 `issuer` 与配置完全一致；缺少必要端点/JWKS 时拒绝；HTTP 客户端带超时与响应上限。
- 授权码流程：生成 `state`、`nonce`、PKCE；回调校验 `state`、ID Token 签名、`iss`、`aud`、`nonce`、过期时间与租户/域约束；校验结果输出为"已验证身份"，交由 TASK-20 落库用户/会话。
- 加密（ADR-0003）：AES-256-GCM，密钥来自 `DELENS_APP_KEY`（32 字节 base64），行 ID 与 `key_version` 作为 AAD；缺少/格式错误的密钥 → 启动失败；库中已有配置但无法解密 → 启动失败并给出"需同时恢复数据库与密钥"的中文提示；secret 永不以明文落库、落日志。
- `OIDC 未完成初始化时不能进入登录流程`：`/auth/*` 登录接口在非 `active` 状态返回 404/409（G3）。
- 提供测试用的假 OIDC 提供方（discovery、JWKS、token 端点）测试辅助包。

### Dependencies

- TASK-01
- TASK-03

### Test seam

- `auth.InitService`：对假 IdP 的集成测试（状态机、并发、令牌、discovery 失败、签名/iss/aud/nonce/租户约束违规）；`auth.Crypto` 的单元测试（加解密往返、AAD 篡改、错误密钥、密钥缺失）；日志断言不含 secret 与哨兵。

### Checklist

- [x] 先在 ADR-0003 追加附录（初始化令牌、密钥与轮换预留、状态机）与 ADR-0006 附录（`go-oidc`、`x/oauth2`，OD-15）
- [x] 红：状态机并发、令牌、discovery/回调校验、加密用例
- [x] 绿：实现 `internal/auth` 的初始化与加密部分，迁移补充初始化令牌哈希列
- [x] 检查点提交（`feat(auth): 实现 OIDC 一次性初始化后端与加密存储`）

### Notes

- 决议依赖：OD-13、OD-15。
- 范围外：用户/会话/管理员授权（TASK-20）、前端（TASK-21）、密钥轮换执行（阶段二）。

## Task TASK-20: 登录、会话与管理员授权

### Goal

在 OIDC 已激活的前提下实现登录、首个管理员的原子产生、会话管理、管理员授权接口与"配置变更需重新认证并使会话失效"。

### Acceptance

- `GET /auth/login` 重定向到提供方；回调后创建会话：随机 256 位令牌，库中只存哈希，Cookie `HttpOnly; Secure; SameSite=Lax`，具备空闲与绝对过期。
- **首个成功登录的用户成为管理员**：事务内行级锁保证并发首次登录只产生一个管理员（并发测试）；后续用户创建为 `pending`，对受保护接口返回 403，直到管理员授权。
- 管理接口（最小集）：`GET /api/me`、`GET /api/users`、`POST /api/users/{id}/grant|revoke`；仅管理员可用；禁止撤销最后一名管理员；撤销后其会话立即失效。
- OIDC 配置变更（`PUT /api/oidc`）要求管理员在近期完成重新认证（`max_age`/`auth_time` 校验）；新配置先经 discovery 校验，失败则保留旧配置；成功后 `config_epoch` 递增，现有会话全部失效（规格 §5、ADR-0003）。
- 状态变更接口有 CSRF 防护（同站 Cookie + 必需的自定义请求头与 JSON 内容类型校验）；登出接口销毁会话。
- 中间件 `RequireSession`、`RequireAdmin` 有明确的 401/403 区分与中文错误；管理 API 响应不含任何密钥或令牌。

### Dependencies

- TASK-19

### Test seam

- 假 IdP + `httptest` 的集成测试：首次登录成为管理员、并发首次登录、普通用户 403、授权后可访问、撤销使会话失效、配置变更使所有会话失效、重新认证过期被拒、CSRF 违规被拒、最后管理员不可撤销。

### Checklist

- [x] 红：上述场景的集成测试
- [x] 绿：实现会话、授权、中间件与路由挂载
- [x] 文档：规格 §5 补充会话与 CSRF 的最终策略
- [x] 检查点提交（`feat(auth): 实现登录会话与管理员授权`）

### Notes

- 决议依赖：OD-13。
- 范围外：角色细分、审计检索权限（阶段二）。

## Task TASK-21: 初始化与登录前端页面

### Goal

实现 Vue 前端的最小可用页面：一次性初始化页、登录页、待授权提示，以及管理员的用户授权列表。

### Acceptance

- 路由守卫依据 `/api/init/status` 与 `/api/me`：未初始化只显示 `/init`；已初始化后 `/init` 不可访问并重定向；未登录进入登录页；`pending` 用户显示"等待管理员授权"；管理员可见用户列表并执行授权/撤销。
- 初始化表单：issuer、client id、client secret（密码输入、提交后立即清空、永不回显）、redirect URI（预填当前站点回调）、租户/域约束、初始化令牌；表单校验与服务端错误（discovery 失败等）均显示中文提示。
- 前端不在 `localStorage`/`sessionStorage`/URL 中保存 secret 或会话令牌；所有写请求携带 TASK-20 要求的 CSRF 头；Cookie 由浏览器自动处理。
- Headless UI 用于对话框/菜单等交互，样式自行实现；无多余依赖。
- `npm run typecheck`、`npm run test`、`npm run build` 通过；README 记录一次手工冒烟流程（本地 PG + 假 IdP 或真实 IdP）。

### Dependencies

- TASK-02
- TASK-20

### Test seam

- Vitest + Vue Test Utils：路由守卫（各状态）、初始化表单（清空 secret、错误展示、不使用 Web Storage）、用户列表授权/撤销；`fetch` 使用 mock。

### Checklist

- [x] 红：守卫与表单行为测试
- [x] 绿：页面与 Pinia store
- [x] 手工冒烟记录
- [x] 检查点提交（`feat(web): 实现初始化与登录页面`，`5110f1c`）

### Notes

- 阶段一不引入端到端浏览器测试工具（风险登记）。
- 范围外：控制台功能页面、规则/分类编辑（阶段二）。

## Task TASK-22: 验收收尾、门槛测试与基准脚手架

### Goal

对照 `initialization.md` 的六条验收门槛逐条核验，整理文档与待研究登记，交付可复用的基准脚手架，并完成全量验证。

### Acceptance

- 门槛测试：`internal/acceptance` 下为 G1–G6 各建一个同名子测试，只串联/引用下层测试的公共入口，不放宽断言；全部在 `integration` 标签下通过。
- 全量验证通过：`gofmt -l .` 无输出、`go vet ./...`、`go test -race -tags integration ./...`、`web/` 的 typecheck/test/build、CI 全绿。
- 文档：
  - `docs/research/fixture-coverage.md`：由 TASK-05 的覆盖率报告生成，列出每个协议的 `verified`/`pending` 及 `captured`/`doc-derived` 状态。
  - 规格、`CONTEXT.md`、ADR 与实现一致；第 5.7 节信息缺口登记逐条复核，已清除项移除、未清除项保留。
  - `docs/plans/initialization.md` 的阶段一状态更新，并指向本计划。
  - README 增加运行、迁移、配置导入、测试的最小指南，状态章节使用事实性表述。
- 基准脚手架：提供 `go test -bench` 入口，覆盖"抽取 + 匹配 + 路由"链路与合成数据生成器；若运行并记录结果，写入 `docs/research/` 并显著标注环境与"合成数据、非代表性规模"，**规格 §8 的性能目标措辞保持"确认前不作对外承诺"不变**（I-07）。
- 最终全局评审（SDD 最终关口）的发现已全部处理或按用户授权豁免并记录。

### Dependencies

- TASK-18
- TASK-21

### Test seam

- `internal/acceptance` 门槛测试；全量命令行验证；CI 结果。

### Checklist

- [x] 红：门槛测试骨架（引用下层入口，初始失败）
- [x] 绿：补齐缺口与文档
- [x] 基准脚手架与（可选）带标注的结果记录
- [x] 复核信息缺口登记与待研究标记
- [x] 全量验证与 CI 通过
- [ ] 检查点提交（`chore(phase-1): 完成阶段一验收与文档收尾`）

### Notes

- 范围外：任何性能或兼容性对外结论。

---

## 9. Issue 映射（PRE-01 回填）

| 任务 | Issue | 提交 |
| --- | --- | --- |
| TASK-01 … TASK-22 | 待创建 | 待回填 |
