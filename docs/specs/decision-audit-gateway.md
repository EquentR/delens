# DeLens 决策 API 审计与成本控制网关规格

## 1. 目标与范围

DeLens 对外提供 `POST /v1/systemone` 和 `POST /v1/decisions` 两个协议入口，支持多个决策上游服务。它从调用方载荷中提取待审计文本，依据规则快照决定是否调用决策上游，支持自定义风险分类注入和结果回填，并异步写入审计事件。

第一版支持：
- **System One 协议**：最多 16 题、纯文本子集（`noul`、`choice`、`score`）
- **Decisions 协议**：基础问题类型、有序题数组、按原序返回答案

图片、`box`、multipart、流式、以及协议未在 fixture 覆盖的问题类型暂不支持，转发给决策上游处理。

**协议契约**：对已验证的 fixture 覆盖请求，DeLens 返回的字段、类型、键名和错误与原协议一致。未有 fixture 的问题类型不生成响应值，转发上游。

## 2. 处理流程

1. **协议入口**：根据路径（`/systemone` 或 `/decisions`）选择对应的协议插件。
2. **解析请求**：协议插件验证请求大小、字段有效性和 trace id。
3. **提取载荷**：从 `state`（System One）或 `input`（Decisions）递归抽取文本，默认最大深度 16（`DELENS_EXTRACT_MAX_DEPTH` / `extract.max_depth`）、最大扫描 64 KiB（`DELENS_EXTRACT_MAX_BYTES` / `extract.max_bytes`），跳过协议元数据键。抽取只取字符串值，对象键按字典序遍历以保证输出确定；超过深度或字节上限时记录截断标志，截断的请求不得短路（未扫描部分可能含风险），按原因码 `EXTRACT_TRUNCATED` 转发上游。
4. **规则匹配**：读取当前不可变规则快照，依次执行白名单、关键词、RE2 正则匹配。白名单为**区间豁免**：仅当关键词/正则的命中区间被某个白名单区间完全覆盖时才豁免该命中；命中白名单本身不代表整体放行，避免攻击者拼接白名单词绕过检测。文本归一化仅做 Unicode 简单大小写折叠。
5. **决策路由**：
   - 规则命中：注入启用的自定义分类问题，调用决策上游。
   - 规则未命中、采样命中：按热更新配置的盲测采样率（`blind_sample_rate`，默认 `0` 关闭）调用决策上游。
   - 规则未命中、未采样，且每个问题都满足短路条件（类型有已验证 fixture、有已验证的安全响应 fixture、命中已声明安全值的问题档案、抽取未被截断）：生成安全响应（短路）。
   - 规则未命中、未采样、但存在不可短路的原因（未知类型、安全值未声明、抽取截断、不支持特性、无法解析）：转发给决策上游，路由状态 `MISS_FORWARD`，并记录原因码。
   详见 ADR-0007。
6. **结果处理**：
   - 解析决策上游响应。
   - 提取自定义分类问题的结果，映射到通用风险标准层。
   - 按标准层配置回填目标协议字段。
   - 协议插件组装并返回响应。
7. **降级处理**：决策上游超时或错误时，按分类对应的策略执行 Fail-Open 或 Fail-Close，标记 `UPSTREAM_FALLBACK`。上游 4xx（调用方请求错误）原样回传，不降级；具体输出与策略聚合见 ADR-0007。
8. **审计记录**：主链路完成后，审计事件写入有界队列。队列满时优先保留命中、拦截、降级事件。

## 3. 协议适配

### 3.1 System One 插件

实现 `POST /v1/systemone` 请求解析、载荷抽取、fixture 验证、响应组装。
- 请求：`model`、`state`、`questions` 对象（题号由调用方指定）
- 响应：`model`、`answers` 按题号对应、`usage`
- Fixture 覆盖：`noul`、`choice`、`score` 三种问题类型
- 已覆盖范围（事实性说明）：上述三种类型的请求、响应与安全响应 fixture 均为 `doc-derived`（源自官方 OpenAPI 示例，位于 `internal/adapters/systemone/testdata/fixtures/`），没有真实抓包（I-01），不构成字节级兼容的依据；响应组装的黄金测试只验证语义相等（类型、键名、值域）。题数上限 16，`score` 等级数只对共同子集 2–10 声明已核实（I-04），`choice` 选项数 1–255。
- 未覆盖范围：`box` 题、图片字段（`image`/`images`/`assets`）、multipart、`stream: true`、未核实的顶层或题目字段、结构化 `instructions`、`score` 等级数在 2–10 之外、未知问题类型，一律原样透传（不注入、不短路）并带原因码；重复键、字段名大小写错误等结构无效请求同样透传（`UNPARSEABLE`）。`box` 与 400/401/413/429/5xx 错误体的 fixture 保持 `pending`（仅 422 校验错误有 OpenAPI 示例），本地错误体只采用 `{"detail": 字符串}` 形状，仍属待研究。

### 3.2 Decisions 插件

实现 `POST /v1/decisions` 请求解析、载荷抽取、fixture 验证、响应组装。
- 请求：`model`、`input`、`questions` 有序数组
- 响应：`model`、`answers` 有序数组、`usage`
- Fixture 覆盖：基础问题类型（`predicate`、`choice`、`score`）
- 已覆盖范围（事实性说明）：上述三种类型的请求、响应与安全响应 fixture 均为 `doc-derived`（源自 OpenAI 官方文档的示例与 schema，位于 `internal/adapters/decisions/testdata/fixtures/`），没有真实抓包（I-01），不构成字节级兼容的依据；响应组装的黄金测试只验证语义相等（类型、键名、值域）。覆盖内容包括：题数 1–400、`choice` 选项 2–255 项（`value` 为字符串或布尔，类型区分）、`score` 等级 2–10 级（索引从 0 开始）、单题 `refusal`、`name` 缺省时答案 `name` 为 `null`、`usage` 的缓存与推理细项透传、字符串或结构化 `input`（消息、`function_call`、`function_call_output`、`input_json`）。可选顶层字段 `prompt_cache_key`、`prompt_cache_options`、`safety_identifier` 保留并透传。
- 已核实的事实（I-02）：官方 Returns schema 与示例显示 `predicate` 答案只有 `type`、`name`、`probability`，没有 `confidence`；`score` 的 `score` 是各等级索引的概率加权期望（可为小数），不是选中的整数等级。
- 未覆盖范围：图片（`input` 与问题 `instructions` 中的 `input_image`）、文件、音频、`stream`、未在官方文档列出的顶层/问题/输入项字段、未知问题类型、`choice`/`score`/题数超出上述范围、重复键等结构无效请求，一律原样透传（不注入、不短路）并带原因码（`UNSUPPORTED_FEATURE`、`UNKNOWN_QUESTION_TYPE`、`UNPARSEABLE`）。`input` 的元数据键清单未穷举（I-03），依官方文档已列字段声明，`input_json.data` 内的同名键按调用方数据处理。错误体 fixture 保持 `pending`，本地错误体只采用 `{"error": {message, type, param, code}}` 形状，仍属待研究。插件不含任何部署版本专用逻辑（I-09）。

## 4. 领域模型

### 4.1 自定义分类与映射

> **扩展规格（2026-11-30）**：自定义分类的参与注入开关（`inject`）、可选回填映射、全局追加/替换映射模式（`injection_mode`）、按请求目标题过滤、管理端动态表单与验收标准详见独立规格 [custom-categories.md](custom-categories.md) 与 [ADR-0010](../adrs/0010-category-injection-modes-and-optional-backfill.md)。

自定义分类定义企业风险类别：
- `code`（唯一标识，发往上游时作 `__delens_<code>` 题号）、名称（仅展示）、判定标准（发往上游的判别指令）
- 启用状态、`inject`（是否参与上游注入）、优先级、降级策略（Fail-Open / Fail-Close）
- 注入到决策上游的问题（题号、问题定义）与可选的显式回填映射

**通用风险标准层**：DeLens 定义一套协议无关的风险结果表示，支持三种标准问题类型：

- `binary`：二元判断（System One `noul` ↔ OpenAI `predicate`）
- `categorical`：多选题（System One `choice` ↔ OpenAI `choice`）
- `ordinal`：有序评级（System One `score` ↔ OpenAI `score`）

每个协议插件负责双向映射：
- **入映射**：从决策上游的协议格式 → 标准层
- **出映射**：从标准层 → 目标协议格式

标准层记录源类型和语义差异以支持可逆映射：
- `binary` 层记录源类型（noul / predicate），处理置信度可选差异
- `categorical` 层记录源选项值类型和顺序，处理对象/数组形式转换
- `ordinal` 层记录源语义（期望值 / 选中值），记录等级数以验证一致性

**映射规则**：
- 置信度缺失：System One noul 映射时 confidence 为 null，业务层如需更细致置信度可单独调用决策上游
- 评级题语义：System One 浮点期望值映射到 OpenAI 时取概率最高的等级，逆向映射时计算加权期望
- 等级数一致性：同一自定义分类在所有协议上的 score 问题等级数必须相同，配置校验拒绝不匹配

**显式回填映射**：协议无关的配置，指定标准层结果的触发条件（概率/选中值/等级阈值）、要覆盖的调用方问题（题号或 `name`），以及标准层表示的高风险值与安全值模板；由协议插件渲染为目标协议答案。详见 ADR-0005 附录 A。

启动加载和每次变更时校验映射一致性和等级数一致性，校验失败的分类不进入规则快照。写入时（仓库与 CLI 导入）非法分类被拒绝并返回完整问题列表；加载时对库中已有的非法分类（例如校验规则升级后）只排除并告警，其余分类继续生效（TASK-13）。详见 `docs/research/universal-risk-standard-layer-analysis.md`。

### 4.2 路由状态（五态）

- `HIT_UPSTREAM`：规则命中，调用决策上游。
- `MISS_SAMPLED_UPSTREAM`：规则未命中但进入盲测采样，调用决策上游。
- `MISS_BYPASS`：规则未命中、未采样且满足全部短路条件，生成协议安全响应。
- `MISS_FORWARD`：规则未命中、未采样，但存在不可短路的原因而转发决策上游。每个路由结果带原因码（`UNKNOWN_QUESTION_TYPE`、`SAFE_VALUE_UNDECLARED`、`EXTRACT_TRUNCATED`、`UNSUPPORTED_FEATURE`、`UNPARSEABLE`、`INJECTION_SKIPPED`），见 ADR-0007。
- `UPSTREAM_FALLBACK`：决策上游失败，按分类策略降级。

决策细则（`internal/router`，TASK-17，在 ADR-0007 基础上的实现选择）：
- 优先级：命中 → 采样 → 短路判定。命中优先于采样，命中时不消耗采样器；抽取被截断时不评估短路。
- **透传请求**（不支持特性、无法解析、未知类型）：规则命中时状态仍为 `HIT_UPSTREAM`，调用上游但**不注入**，原因码取透传原因；未命中时为 `MISS_FORWARD`，不参与采样（无法注入，采样没有意义，也避免污染盲测采样统计）。
- 注入范围：仅 `HIT_UPSTREAM` 与 `MISS_SAMPLED_UPSTREAM` 且请求未被透传时注入；`MISS_FORWARD` 与 `MISS_BYPASS` 不注入。`HIT_UPSTREAM` 与 `MISS_SAMPLED_UPSTREAM` 在抽取被截断时附带 `EXTRACT_TRUNCATED` 原因码；分类因预算被跳过时原因码记为 `INJECTION_SKIPPED`（事件只有一个原因码字段，该原因优先，以保证长期保留）。
- 缺失的信息一律按不可短路处理：`fixtures.min_level`（经 `DELENS_FIXTURES_MIN_LEVEL` / YAML `fixtures.min_level` 配置，默认 `doc-derived`）缺失或非法、插件未给出短路判定、插件给出未知原因码（记为 `UNKNOWN_QUESTION_TYPE`）。插件声称可短路却无法生成安全响应时，退回 `MISS_FORWARD`（`SAFE_VALUE_UNDECLARED`），不猜测安全值。
- 无快照：返回协议的 503（`not_ready`），不放行、不写审计事件（没有合法的路由状态）。
- 降级：上游错误（`Error.Fallback()` 为真）、注入计划失败、响应解析失败都按聚合策略降级：命中规则关联分类与实际注入分类中任一 `close` → `close`，否则有已知分类 → `open`，无已知分类 → 全局默认（经 `DELENS_DEFAULT_DEGRADE_POLICY` / YAML `default_degrade_policy` 配置，默认 `open`）。`open` 返回调用方**原请求**（不含注入题）的协议安全响应，无法生成时与 `close` 一样返回协议风格 5xx；上游 4xx 状态码、白名单头与体原样回传、不降级；调用方取消不降级、不写响应。
- 审计事件中的 `upstream_model` 来自调用方请求体，只接受短标识符形状，其余置空（G4）。

## 5. 认证与管理（MC-01，本地用户为主、OIDC 可选）

> 本节已按 ADR-0003 附录 D 重写（2026-11-28，MC-01）。原"OIDC 为首要认证来源 + 初始化令牌"的设计被本地管理员注册取代：OIDC 配置变更不再可能把系统锁死。

DeLens 以本地用户名+密码为主要认证方式，OIDC 是可选的外部身份绑定手段。OIDC 配置存于 PostgreSQL，不写入配置文件，client secret 使用应用级密钥（`DELENS_APP_KEY`）加密存储，只写不读。

- **初始化**：库中没有任何用户时，`POST /api/init/register` 开放注册首个本地管理员（用户名 3–64 字符 `[a-zA-Z0-9_.-]+`，密码 ≥12 字符且不超过 bcrypt 的 72 字节上限，bcrypt 存储）。无需任何令牌；首个管理员创建后该入口永久关闭（404），并发注册只产生一个管理员（经 `oidc_config` 行锁串行化）。**注册成功即签发会话（注册即登录）**：用户刚设置密码，立即要求重新输入没有意义。部署方须在首次启动后立即完成注册或经防火墙隔离（首启隔离写入部署步骤）。
- **本地登录**：`POST /api/auth/login`（`{username, password}`）。失败统一 401 `invalid_credentials`，不区分用户不存在与密码错误；无论用户是否存在都执行一次 bcrypt 对比（时间侧信道防护）。通过后签发会话（`auth_source='local'`）。未做限速（已知缺口，阶段二补充）。
- **OIDC 状态机**（简化）：`unconfigured`（未配置，OIDC 登录入口 409 `oidc_not_active`）与 `active`（已配置且 discovery 校验通过）。管理员经 `PUT /api/oidc` 提交配置，discovery 校验通过即置为 `active`，失败保留旧配置；`DELETE /api/oidc` 清除配置回到 `unconfigured`。原 `configured_unverified` 与初始化令牌流程已废弃。
- **OIDC 登录**：`GET /auth/login` 重定向到提供方，授权请求带 `state`、`nonce`、PKCE（S256）；`state` 绑定到发起流程的浏览器（HttpOnly `delens_login` Cookie，回调必须回送）。回调成功后按 `(issuer, sub)` 查用户：active 用户签发会话（`auth_source='oidc'`）并 302 到 `/`；pending 用户与不存在的用户（自动创建为 pending，username 从 email/preferred_username 派生，冲突追加短后缀）不签发会话，302 到 `/pending`；已撤销用户同样不签发会话。**新建 pending 用户在提交的事务内落库**（否则管理员无可授权对象），仅不创建会话。OIDC 用户一律不自动成为管理员；更换 issuer 后无自动提权。
- **会话**：256 位随机令牌（base64url），库中只存 SHA-256；Cookie `delens_session`，`HttpOnly; Secure; SameSite=Lax; Path=/`。空闲过期默认 30 分钟（滑动，`last_seen_at` 至多每分钟写一次），绝对过期默认 8 小时。会话在以下情形立即失效：登出、用户被撤销（同事务删除其全部会话，校验时也复查用户状态）、过期；OIDC 会话（`auth_source='oidc'`）额外在 `config_epoch` 与当前配置不一致时失效——本地会话豁免，OIDC 配置变更不会踢出本地管理员。
- **配置变更** `PUT /api/oidc`：仅需有效管理员会话（不要求近期重新认证，ADR-0009）。新配置先做格式与 discovery 校验，失败保留旧配置；成功后事务内 `config_epoch` 与 `init_revision` 递增（进行中的授权流程作废）并**只删除 `auth_source='oidc'` 的会话**。`client_secret` 留空表示沿用旧 secret，仅当 issuer 与 client id 不变时允许；首次配置必须提供。`GET /api/oidc` 返回脱敏元数据（state、issuer、client_id、redirect_uri、tenant_constraint、has_secret），不含 secret 或其密文。
- **用户管理**（仅管理员）：`GET /api/users`、`POST /api/users/{id}/grant|revoke`、`POST /api/users/{id}/reset-password`（`{password}` ≥12 字符，bcrypt 更新并使该用户全部会话失效）；不得撤销最后一名管理员（409 `last_admin`）。`GET /api/me` 对任意已登录用户开放。响应不含 client secret、密码哈希、会话令牌或其哈希。
- **初始化状态**：`GET /api/init/status` 返回 `{"state": "unconfigured"|"active", "has_users": bool}`，始终可读；`has_users=false` 时前端进入注册页。
- **CSRF**：所有状态变更请求（POST/PUT/DELETE，含 `/auth/logout`、`/api/auth/login`、`/api/init/register`）必须带请求头 `X-DeLens-CSRF: 1` 且 `Content-Type: application/json`（允许 charset），否则 403 `csrf_rejected`。该头无法由跨站表单或简单请求添加，跨站 `fetch` 添加它会触发 CORS 预检，而服务不返回任何 CORS 许可头；SameSite=Lax 再阻止跨站子请求携带 Cookie。
- **中间件**：`RequireLogin`（任意状态的有效会话）、`RequireSession`（有效会话且已授权）、`RequireAdmin`；未登录 401 `unauthenticated`，待授权 403 `pending_authorization`，已撤销 403 `account_revoked`，非管理员 403 `admin_required`，错误消息为中文。
- 细节与已知缺口见 ADR-0003 附录 D；重新认证流程（`auth_time`、`/auth/login?reauth=1`）代码保留供后续敏感操作使用，MC-01 没有任何接口要求它。

### 5.1 管理控制台 API（MC-02~MC-04，ADR-0009）

管理控制台 API 位于 `/api/` 前缀。除 `/api/init/*`、`/api/auth/login`、`GET /api/me` 与认证流程端点外，资源读写默认要求管理员会话；审计检索（`GET /api/audit-events`）与运行总览（`GET /api/overview`）对所有已授权用户开放。写操作复用与 CLI 相同的校验、事务、版本与热更新通知链路，失败不产生部分写入。

- **调用方 API Key 与策略组**：`/api/api-keys`（签发、列表、禁用、绑定策略组 `PUT /api/api-keys/:id/policy-group`）与 `/api/policy-groups`（可复用策略组 CRUD：覆盖 `injection_mode`、注入分类子集 `category_codes` 与 `blind_sample_rate`；未绑定 Key 继承全局，规则与问题档案保持全局）。密钥格式 `dlns-` + 32 字节随机数 base64url；库中存 SHA-256 哈希与加密密文。策略组变更经 `delens_rules` 通道随快照热更新；正被 API Key 引用的策略组删除时返回 `409 in_use`。
- **决策上游**：`/api/upstreams`（多端点账号池 CRUD、启停、按协议分池调度与实时熔断状态摘要）。每个账号可配地址、`model` 改写、优先级（大优先）、权重（同优先级加权轮询）、启用状态与超时；凭证以 `DELENS_APP_KEY` AES-256-GCM 加密（AAD `delens/upstream-account/<id>/v<version>`，兼容旧表迁移密文），只写不读；数据库配置为唯一来源（移除单端点 URL/Key 环境变量覆盖），经 `delens_rules` 通知通道热更新；网关内采用同协议最高优先级可用层平滑加权轮询、被动熔断（含 429 `Retry-After` 冷却、半开单请求探测）与可重试失败跨账号故障转移（无主动定时探测）。`POST /api/upstreams/:id/test` 与 `POST /api/upstreams/test` 发送最小合成请求做连接测试，仅返回脱敏诊断（reachable/auth_rejected/http_error/network_error/not_configured），不记入审计。
- **核心配置**：`/api/rules`、`/api/categories`、`/api/profiles` 的 CRUD、全局注入模式读写（`/api/config/injection-mode`）、盲测采样率读写（`GET/PUT /api/config/sampling`，`blind_sample_rate` 取值 `[0,1]`，随快照热更新）、审计留存与分层 GC 策略（`/api/config/audit-settings`、`/api/audit-gc/*`）、外部审计外发配置与测试（`/api/config/telemetry`、`/api/telemetry/status`，详见 [audit-gc-and-telemetry.md](audit-gc-and-telemetry.md)）与调用方目标题观测缓存查询（`/api/observed-questions`，详见 [custom-categories.md](custom-categories.md)）。规则写入时 `category_code` 非空必须引用已存在的分类（ADR-0008 A.4 缺口已补齐；存量悬空引用在加载时不额外拒绝）；删除仍被规则引用的分类返回 409 与引用规则列表。`/api/config/import`（`dry_run`/`prune` 参数，返回校验问题或增删改预览）、`/api/config/export`、`/api/config/status`（已提交版本、本实例生效版本、加载告警、条目计数）。
- **审计查询**：`GET /api/audit-events` 支持 `trace_id`、`protocol`、`route_state`、`api_key_id`、`category_code`、`triggered_only`、`min_probability`、`rule_query`、`since`/`until` 过滤与 `limit`（≤200，默认 50）/`offset` 分页，按时间降序；返回结构化摘要（含 `api_key_id` 与管理员命名的 `api_key_name` 归属），原始请求文本与完整上游响应不在返回字段中（表中本不存在，G4）。

### 5.2 调用方鉴权（MC-02）

决策 API 入口（`/v1/*`）要求调用方携带 `Authorization: Bearer dlns-…`。鉴权中间件在解析请求体之前校验：缺失或非 Bearer 的 Authorization、形状非法的密钥、不存在或已禁用的密钥一律以 401 拒绝，错误体为 `{"error":{"message","type":"invalid_request_error","code":"invalid_api_key"}}`（对齐 OpenAI 兼容 API 的公开约定，doc-derived，真实上游错误体未经抓包核实，见 §9 信息缺口）；响应不区分"密钥不存在"与"已禁用"。有效密钥放行，调用方凭证与转发使用的上游凭证完全分离。该中间件只作用于 `/v1/*`，不影响 `/api/*`、`/healthz` 与 `/readyz`。

## 6. 数据与审计

审计事件保存规范化的中间表示：
- Trace id、协议类型、路由状态
- 命中的规则 id、分类 code、自定义问题结果
- 决策上游模型、延迟、是否降级
- 结构化响应摘要（无原始文本）

原始文本和完整决策上游响应默认不保存。若启用受控取证，原文须加密、限定保留期并记录访问。

事件按保留层级分类：
- **长期**：规则命中、拦截决策、关键降级事件
- **短期**：普通放行、盲测采样事件

### 6.1 事件字段与保留层级（TASK-16）

`audit.Event` 为强类型结构，字段与 `audit_events` 列一一对应，不含任何自由文本或任意 map（新增字段须同步更新序列化白名单黄金测试与表结构检查的允许清单）：

| 字段（列） | 说明 |
| --- | --- |
| `created_at` | 事件时间；缺省为入队时刻 |
| `trace_id` | 追踪 ID；不满足 `trace.Valid` 的值会被丢弃（置空），因其可能夹带原文 |
| `protocol` | 协议标识（`systemone` / `decisions`） |
| `route_state` | 五态路由状态 |
| `route_reason` | 路由原因码（可空），含 `INJECTION_SKIPPED` 等 |
| `matched_rule_ids`、`category_codes` | 命中的规则 id、分类 code 列表 |
| `question_results` | 自定义问题结果摘要数组，元素仅含：`code`、`kind`、`source_type`、`probability`、`level`、`option_index`、`triggered`、`degraded` |
| `upstream_model`、`latency_ms`、`fallback` | 决策上游模型、延迟、是否降级 |
| `api_key_id`、`api_key_name` | 调用方 API Key 归属 ID（可空）与签发时名称快照（管理员命名配置标识，不含密钥或请求原文） |
| `caller_questions_forwarded`、`caller_questions_replaced`、`caller_questions_synthesized` | 调用方原题的答案来源计数：发往上游、被分类接管合成、按问题档案合成（ADR-0011）；非负整数，未调用上游时为 0，不含题号 |
| `retention_tier` | `long` / `short`，由写入前的推导规则决定，调用方给定的值会被覆盖 |

保留层级推导（`audit.DeriveTier`）：
- **长期**：路由状态为 `HIT_UPSTREAM`；降级（状态为 `UPSTREAM_FALLBACK`、`fallback` 为真或任一问题结果 `degraded`）；拦截（任一问题结果 `triggered`）；路由原因为 `INJECTION_SKIPPED`（被跳过的分类）。
- **短期**：其余，即盲测采样（`MISS_SAMPLED_UPSTREAM`）、短路放行（`MISS_BYPASS`）与普通转发（`MISS_FORWARD`）。

队列与写入为**尽力而为**，不对可靠性与事件去重作承诺（仍属待研究，信息缺口 I-05）；分层 TTL 清理与可选外部采集外发（OTLP/HTTP、Langfuse）见扩展规格 [audit-gc-and-telemetry.md](audit-gc-and-telemetry.md) 与 [ADR-0012](../adrs/0012-audit-tiered-gc-and-telemetry-export.md)：
- `Emit` 不阻塞主链路；两级有界队列（长期、短期）满载时先丢弃短期事件，长期事件可借用短期队列空位或挤掉最旧的短期事件，两级都被长期事件占满时才丢弃长期事件；丢弃数量按层级计数并以中文日志限频告警。
- 后台写入器按批量大小/时间间隔批量写入，数据库失败时有限次退避重试，仍失败则丢弃并按层级计数；关闭时在给定期限内排空，期限到达则丢弃剩余事件并返回错误。
- 队列容量、批量、间隔、重试次数均为未经基准测试确认的起步值。

## 7. 技术约束

- **后端**：Go 1.26+（以 `go.mod` 的 `go` 指令为准，由依赖链要求），使用 Gin、GORM、pgx 等参见 ADR-0006。
- **前端**：Node.js 18+，Vue 3 + Vite。
- **数据库**：PostgreSQL 16+，支持原生 LISTEN/NOTIFY。
- **部署**：单二进制（后端）+ 前端静态资源内嵌或分离部署。

## 8. 性能与基准

初筛目标为单请求线性扫描，规则快照通过原子指针替换。

性能指标需在代表性规模下测量：
- 单请求线性扫描：P99 < 2 ms（不含决策上游调用）
- 规则热更新延迟：< 500 ms
- 分区清理、队列满载可靠性：待基准测试确认

指标确认前不作对外承诺。

### 8.1 规则热更新实现细节（TASK-10）

热更新的实现细节如下；其延迟目标仍属上文"待确认"的指标，实现只记录延迟日志，不作承诺（信息缺口 I-07）。

- **存储**：规则保存在 `rules` 表，规则集版本保存在单行表 `rules_revision`。规则整体作为一个版本化集合：`Save` 在一个事务内先校验（非法规则整次拒绝并返回全部错误，不写库），再递增版本、整体替换规则，并在**同一事务内**调用 `pg_notify`；对版本行的更新同时让并发写者串行化。读取（`Load`）在只读的可重复读事务中同时取得版本与全部规则，不会读到半新半旧的规则集。
- **通知**：通道 `delens_rules`，载荷只含变更范围与规则集版本（如 `{"scope":"rules","version":12}`），不含规则内容；监听器不依赖载荷内容，收到任何通知都全量重载。
- **监听器**：使用独立的 pgx 连接（不占用 GORM 池，ADR-0006），先 `LISTEN` 再全量加载，使二者之间的变更不会被漏掉。多条通知在合并窗口（默认 100 ms）内只触发一次重载。
- **失败行为**：数据库不可读、规则非法、候选构建失败都只记录中文告警，保持当前快照；候选快照构建通过后才原子替换。失败后按指数退避（默认 500 ms 起、30 s 封顶）重试，成功后重置。
- **断线恢复**：监听连接中断后按同样的指数退避重连；**重连成功后立即全量重载**（NOTIFY 在断线期间不保证送达）。监听始终不可用且尚无快照时，降级为按退避节奏全量加载，避免服务一直不可用。
- **周期对账**：每隔 `DELENS_RULES_RECONCILE_INTERVAL`（默认 1m）全量重载一次，作为通知丢失的兜底。
- **就绪检查**：尚无首个有效快照时 `/readyz` 返回 503，`rules_snapshot` 检查项失败，并在 `reasons` 中给出粗粒度的中文原因（未加载、无法读取规则、规则非法；不含底层错误细节）。构建出首个快照后即视为就绪，之后的重载失败不会撤销就绪（继续使用旧快照）。网关在无快照时必须拒绝请求而不是放行（TASK-18）。
- **范围外**：规则管理 API/UI（阶段二）。
- **分类与问题档案（TASK-13）**：自定义分类（`categories`）与问题档案（`question_profiles`）与规则同属一个配置集：三类写入共用 `rules_revision` 这一个版本计数（表名为历史命名），在同一事务内校验、递增版本并发出通知（范围 `rules` / `categories` / `profiles` / `config`，仍用通道 `delens_rules`）。快照由规则匹配器、分类索引与问题档案集组成并整体替换：规则非法使整个候选失败；非法分类/档案只被排除并告警，不使候选失败。配置入口见 ADR-0008 附录。

## 9. 待研究

- System One 和 Decisions 协议在目标决策上游的完整 fixture 覆盖范围
- 决策上游认证、限流、错误格式的通用标准
- PostgreSQL 历史时间分区裁剪演进、事件去重、队列可靠性基准细节（I-05，分层分批 GC 已由 ADR-0012 收口）
- 外部采集端（Langfuse / OTLP Collector）不同部署版本的属性渲染与限流细节（需按部署版本核查）
