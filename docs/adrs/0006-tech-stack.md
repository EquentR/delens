# ADR-0006：技术栈选型

- 状态：已接受
- 日期：2026-11-28

## 背景

项目进入实现阶段前需要确定后端、前端和工具链的具体框架选型，避免实现过程中重复决策。

## 决策

### 后端

| 层次 | 选型 | 理由 |
| --- | --- | --- |
| HTTP 框架 | [Gin](https://github.com/gin-gonic/gin) | 生态成熟、性能好、中间件丰富 |
| ORM | [GORM](https://gorm.io/) | Go 生态主流 ORM，PostgreSQL 支持完善 |
| PostgreSQL 驱动 | [pgx v5](https://github.com/jackc/pgx) | 性能优于 lib/pq，原生支持 LISTEN/NOTIFY |
| 数据库迁移 | [goose](https://github.com/pressly/goose) | 轻量、SQL 文件为主、无额外运行时依赖 |
| 日志 | [zap](https://github.com/uber-go/zap) | 结构化日志、高性能、生产级 |
| 加密 | Go 标准库 `crypto/*` | 密钥加密需求简单，无需外部依赖 |
| 测试 | [testify](https://github.com/stretchr/testify) | 断言清晰、主流选择、生态广泛 |

**职责划分**：
- Gin：HTTP 路由、请求中间件（鉴权、日志、trace id 注入）
- GORM：配置、审计事件、OIDC 配置的 CRUD
- pgx：单独负责 LISTEN/NOTIFY 热更新通知，与 GORM 连接池并行
- 规则快照热更新通过独立 goroutine 监听 PostgreSQL 通知，不走 GORM 钩子

### 前端

| 层次 | 选型 | 理由 |
| --- | --- | --- |
| 框架 | [Vue 3](https://vuejs.org/) | 轻量、Composition API 灵活 |
| 构建工具 | [Vite](https://vitejs.dev/) | 开发体验好、构建速度快 |
| UI 组件 | [Headless UI](https://headlessui.com/) | 无样式绑定、按需使用、定制灵活 |
| HTTP 客户端 | 原生 `fetch` | 管理控制台请求简单，无需额外依赖；特殊场景（进度、取消）按需引入 axios |
| 状态管理 | [Pinia](https://pinia.vuejs.org/) | Vue 3 官方推荐，API 简洁 |

## 后果

- 前后端均无需强依赖大型全家桶框架，各依赖职责清晰。
- pgx 和 GORM 并行使用时需要注意连接池配置，避免超出 PostgreSQL 连接数限制。
- Headless UI 需要自行实现样式，初期管理控制台 UI 开发量略高于使用完整组件库，但不引入额外样式约束。

## 附录 A：依赖补充（2026-11-28，OD-15）

本附录补充首版实现必需、但上文未列出的依赖：

- 前端：`vue-router`（管理端页面路由）、TypeScript 与 `vue-tsc`（类型检查）、Vitest 与 Vue Test Utils（单元测试）、包管理器 npm（锁文件入库）。
- 后端：OIDC 使用 `coreos/go-oidc/v3` 与 `golang.org/x/oauth2`（TASK-19 引入）。
- 关键词匹配：先用标准库实现；仅当基准在代表性规模下证明不足时，再评审是否引入 Aho-Corasick 类库。
- 前端构建产物输出到 `internal/webui/assets`（不使用 `dist` 目录名，避免被忽略规则排除嵌入占位文件）。

## 附录 B：前端追加依赖（2026-11-28，管理控制台阶段）

管理控制台实现阶段在附录 A 的基础上允许引入以下前端依赖：

| 依赖 | 用途 | 引入条件 |
|---|---|---|
| [TanStack Table](https://tanstack.com/table) | 规则列表、审计列表等密集表格的排序、分页、筛选逻辑 | 默认引入 |
| [Element Plus](https://element-plus.org/) | 表单、弹窗、日期选择等复杂交互组件 | 表格以外的 UI 复杂度证明引入必要时可选引入；若引入则需同步更新本附录 |

- TanStack Table 是 headless 库，无内置样式，与 Headless UI 技术路线一致；引入不影响样式体系。
- Element Plus 是全量组件库，引入前需确认包体积对管理控制台场景可接受（管理端非性能敏感）。
- 两者均通过 npm 管理，锁文件入库。

## 附录 C：OIDC 依赖的使用范围（2026-11-28，OD-15，TASK-19）

- `github.com/coreos/go-oidc/v3`：discovery 文档获取与 `issuer` 比对、JWKS 获取与 ID Token 签名/`iss`/`aud`/`exp` 校验。`nonce`、`azp`、租户/域约束由 `internal/auth` 自行校验（库不负责）。其传递依赖 `go-jose/v4` 仅用于 JWT 验签，不直接 import。
- `golang.org/x/oauth2`：授权码流程（授权地址、PKCE S256、令牌端点交换）。
- 两者共用 `internal/auth` 构造的 HTTP 客户端（超时、响应体上限、HTTPS 重定向约束），通过 `oidc.ClientContext` 注入，不使用 `http.DefaultClient`。
- 不引入其他 OIDC/会话库；应用密钥加密使用标准库 `crypto/aes` 与 `crypto/cipher`（AES-256-GCM），与上文"加密"选型一致。
- 版本由 `go.mod` 锁定（首次引入：go-oidc v3.21.0、x/oauth2 v0.38.0）。
- 测试用的假 OIDC 提供方（`internal/auth/fakeidp`）只使用标准库，不引入额外依赖。

## 附录 D：包管理器切换 pnpm 与 YAML 启动配置（2026-11-29）

- 前端包管理器由 npm 切换为 pnpm：`web/pnpm-lock.yaml` 入库，`package.json` 以 `packageManager` 字段锁定 pnpm 版本，CI 使用 `pnpm install --frozen-lockfile`。附录 A/B 中"npm（锁文件入库）"的表述由本附录取代。
- 后端新增 YAML 启动配置文件（`--config` / `DELENS_CONFIG` 指定）：合并优先级为命令行标志 > 环境变量 > 配置文件 > 默认值。应用密钥与上游凭证可写入配置文件，但不进入 `config.Config` 结构（机密字段禁令不变），加载后以环境变量形式补齐给 `internal/auth` 与 `internal/upstream`。OIDC 配置仍只允许写入数据库，配置文件中的 `oidc` 节会被拒绝。YAML 解析使用 `go.yaml.in/yaml/v3`（原为传递依赖，本附录提升为直接依赖），开启 `KnownFields` 严格模式拒绝未知键。

## 附录 E：规则匹配器优化选型（2026-12-06，P1-6）

- **基准实测结论**：在代表性生产规模（100–1000 关键词 + 20 正则 + 30 白名单、最高 64 KiB 文本）下，原线性实现（逐规则 `strings.Index` + `regexp.FindAllStringIndex` + 无条件 `omap` 预分配）耗时显著高于 2 ms 预算（300 关键词纯字面量在 64 KiB 下约 6.08 ms，叠加 20 条正则后约 35.55 ms）。
- **外部库评估与最终选择**：经评估 `github.com/petar-dambovaliev/aho-corasick`、`github.com/BobuSumisu/aho-corasick` 与 `github.com/coregx/ahocorasick` 后，未引入新的外部依赖，而是在 `internal/rules` 内实现零外部依赖的字节等价类预乘 DFA（Aho-Corasick），原因如下：
  1. `coregx/ahocorasick`（v0.3.1）仅提供 `LeftmostFirst`/`LeftmostLongest`，不支持枚举与白名单豁免所需的全部重叠命中区间；
  2. `BobuSumisu/aho-corasick`（v1.0.3）使用 `[256]int64` 转移表且对 `string` 输入会拷贝生成 `[]byte`；
  3. `petar-dambovaliev/aho-corasick` 尚未发布语义化正式 tag，且每次命中在堆上分配 `Match` 并拷贝 `string` 为 `[]byte`；
  4. 自建约 170 行的字节等价类预乘 DFA 直接按只读索引读取 Go `string`（零字符串拷贝、零每次命中堆分配、单次扫描同时驱动白名单、关键词与正则必含字面量预过滤），结合 `fold()` 零分配快速路径与 `regexp/syntax` 必含字面量预过滤（不完备情况安全回退全量正则），在不增加第三方依赖的前提下获得更高吞吐与可控内存布局。
  5. 若未来规则集扩展到需要流式跨块匹配或更复杂词法特性，可再按本附录重新评估引入外部库。
