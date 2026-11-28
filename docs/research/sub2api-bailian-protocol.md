# Sub2API、TypeSafe 与阿里云百炼决策协议核查

核查日期：2026-11-28。Sub2API 源码以 `main` 提交 `4233cc3d8018bf2f399c4c366d94067c42eb697e` 为准，另交叉核对发布版 `v0.2.25` 的路由和模型映射。研究基于源码、官方 OpenAPI 和文档示例，未使用真实凭证发起模型调用。[Sub2API 固定提交][sub-commit] · [Sub2API 发布版 v0.2.25][sub-release]

## 路径与协议归属

| 调用方 → 接收方 | 已确认的端点 | 请求和答案的对应方式 | 主源 |
| --- | --- | --- | --- |
| 客户端 → Sub2API 的 TypeSafe 网关 | `POST /v1/systemone` | `state` 加 `questions` 对象。客户端模型名固定为 `jev-latest` | [路由][sub-route] · [请求校验][sub-schema] |
| 客户端 → TypeSafe 原生服务 | `POST https://api.typesafe.ai/v1/systemone` | `state` 加 `questions` 对象，`answers` 按问题键返回 | [TypeSafe OpenAPI][ts-openapi] |
| 客户端 → 阿里云百炼决策模型 | `POST https://{WorkspaceId}.{region}.maas.aliyuncs.com/compatible-mode/v1/systemone` | `state` 加 `questions` 对象，`answers` 按问题键返回 | [百炼决策模型 API][ali-decision] |
| 客户端 → OpenAI Decisions | `POST https://api.openai.com/v1/decisions` | `input` 加有序 `questions` 数组，`answers` 按原顺序返回 | [OpenAI Decisions API][oa-decision] |

Sub2API 的固定提交和核查发布版均注册 `/v1/systemone`，未在网关路由文件发现 `/v1/decisions`。官方仓库中存在增加 Decisions 路由和双向协议转换的公开提案，核查时均为开放、未合并状态。TypeSafe 的官方 OpenAPI 路径清单只有 `/v1/models` 和 `/v1/systemone`，百炼决策 API 文档也只列出 `/compatible-mode/v1/systemone`。[固定路由源码][sub-route] · [发布版路由][sub-release-route] · [原生 Decisions 提案 #8849][sub-pr-native] · [双向转换提案 #7948][sub-pr-bridge] · [TypeSafe OpenAPI][ts-openapi] · [百炼 API][ali-decision]

## TypeSafe System One 请求与 `questions`

原生 REST 使用 Bearer API Key。JSON 必填 `model`、`state` 和 `questions`。`model` 是模型名或别名，通过 `GET /v1/models` 发现可用值。`state` 是所有问题共同评估的内容，接受字符串、对象或数组。`questions` 是至少一项的 JSON 对象，键由调用方指定，值为带 `type` 的问题定义。题号用于关联响应，TypeSafe 文档明确说明题号不会送入模型，判断条件应写在 `instructions` 或 `criteria`。同一批问题共享 `state` 且独立评估，在某题中无法直接读取另一题的答案。[TypeSafe API][ts-api] · [问题语义][ts-questions]

| `type` | `questions[id]` 的判断定义 | `answers[id]` 的结果字段（另含 `type`） |
| --- | --- | --- |
| `noul` | 可用 `instructions` 写是非问题或命题。可选 `criteria` 对象用字符串键 `true`、`false` 说明两个结果的条件 | `noul` 为 P(是)，范围 0–1。0.5 表示两边等可能，无单独的 `confidence` |
| `choice` | 必填 `criteria` 对象，映射选项名到描述。TypeSafe OpenAPI 允许 1–255 项，描述可为 `null` | `choice` 是最高概率的选项键，`probabilities` 是按选项键索引的概率分布，`confidence` 是另外给出的置信度 |
| `score` | 必填 `criteria` 数组，依次描述从低到高的等级，索引从 0 开始。TypeSafe OpenAPI 定义 1–10 级 | `score` 是等级索引的概率加权期望，可以为小数。`probabilities` 和 `legend` 都以等级索引的 JSON 字符串为键，另有 `confidence` |
| `box` | TypeSafe 原生图像定位题，`instructions` 描述定位目标，需要图片能力和实验开关 | `box` 含 `top`、`bottom`、`left`、`right` 四条归一化边坐标。`confidence` 可为 `null` |

字段的请求和响应约束见 [TypeSafe System One API][ts-api]。原生 OpenAPI 中 `instructions` 可省略、可为 `null`，也支持字符串、对象或数组。原生可用 `assets` 及 JSON Base64 或 multipart 传图，图片和 `box` 需要 `TypeSafe-Danger-Zone-Images: true`。成功响应的顶层必填字段是 `model`、`answers` 和 `usage`，响应 `model` 可能与请求别名不同。`usage` 包含 `input_tokens`、`output_tokens`。官方说明 `confidence` 与某个选项的概率是不同的信号，业务阈值由调用方定义。[原生字段][ts-api] · [置信度语义][ts-confidence] · [图片协议][ts-images]

## Sub2API 实际转发行为

- **准入与校验。** 固定提交要求网关 API Key 绑定 TypeSafe 分组或可把请求路由到 TypeSafe 的 Composite 分组。路由读取 JSON，`state` 接受字符串、对象、数组，`questions` 必须是非空对象。目前只接受 `noul`、`choice`、`score`，显式 `stream: true` 会被拒绝。校验器对请求顶层、题号表和各问题对象拒绝重复键，并要求已知字段按规范大小写书写。`choice` 要求对象但未检查 1–255 项，`score` 要求至少一级但未在本地执行上游的最大级数限制。[网关处理器][sub-handler] · [校验源码][sub-schema]
- **URL 与模型映射。** 网关选择 TypeSafe `apikey` 账号，向账号 `base_url` 拼接 `/v1/systemone`，以该账号的 Key 设置上游 Bearer 鉴权。默认上游为 `https://api.typesafe.ai`。对接百炼时，按当前源码推导的 `base_url` 是 `https://{WorkspaceId}.{region}.maas.aliyuncs.com/compatible-mode`，以账号 `model_mapping` 将入口的 `jev-latest` 映射到 `decision-model` 或 `decision-model-preview`。固定提交与 `v0.2.25` 都已在转发前改写顶层 `model`，单测覆盖映射到 `decision-model-preview`。早期 issue #7985 的映射未生效报告只反映其报告环境，当前实装以固定源码与测试为准。[请求构造][sub-client] · [转发源码][sub-forward] · [发布版转发源码][sub-release-forward] · [映射单测][sub-mapping-test] · [历史 issue #7985][sub-old-issue] · [百炼 API][ali-decision]
- **头和错误。** 上游请求构造器设置 `Authorization` 和 `Content-Type: application/json`，当前转发器没有转发 TypeSafe 的图片或长上下文开关。上游成功响应限 4 MiB、要求 JSON 对象。网关以原响应体返回成功结果，宽容读取 `model`、`usage` 供计费使用，未对 `answers` 逐项做协议校验。上游 400、413、422 保留状态码但由网关重写错误消息，其他失败依策略切换账号或转为网关错误。[请求和响应实现][sub-client] · [转发和错误策略][sub-forward] · [网关处理器][sub-handler]
- **Sub2API 自带内容审核。** 仓库还有一个单独的 TypeSafe 审核适配器，内置版本 `content-audit-13-zh-v1` 的 13 个独立中文 `noul` 问题，抽取文本并计数跳过的图片，以 `answers[id].noul` 作为风险类别分值。类别语义由适配器的规则文字定义。源码注释明确未承诺 OpenAI 审核政策等价。[审核适配器][sub-audit] · [审核专用应答校验][sub-client]

## 阿里云百炼决策模型

百炼明确将该接口标为 TypeSafe System One，并提供 DashScope SDK、TypeSafe Python SDK 和 HTTP 示例。请求头要求 `Authorization: Bearer $DASHSCOPE_API_KEY`、`Content-Type: application/json`。`model`、`state`、`questions` 必填。`model` 接受 `decision-model` 或 `decision-model-preview`，`state` 接受字符串、对象或数组，题号由调用方定义。文档公开的子集是 `noul`、`choice`、`score`，`instructions` 记为可选字符串。每次最多 16 道题，`choice` 为 1–255 项，`score` 为 2–255 级。正式版另公开 `image` / `images`，元素为含 `url` 的对象，接受公开图片 URL 或 Base64 Data URL。文档对图片公开每题最多 4 张、每请求最多 16 张。[百炼 API 请求参数][ali-decision-request]

成功响应列出 `model`、`request_id`、`answers`、`usage.input_tokens`、`latency_ms`。`answers` 按题号对应，每个答案含 `type`。`noul` 返回 `noul` 概率，`choice` 返回选项键、分布和置信度，`score` 返回索引期望、等级图例、分布和置信度。`usage.output_tokens` 没有列入百炼返回参数，转发或计量逻辑应允许缺失。[百炼 API 返回参数][ali-decision-response] · [Sub2API 计量解码][sub-client]

正式版文档列出 268,288 Token 上下文和文本、图像输入。预览版为 65,536 Token、仅文本，其模型页把北京和新加坡标为限时免费。正式版页面列出按输入 Token 计费的地域价格。套餐、配额、定价以实际业务空间及官方现行页面为准。[正式版模型信息][ali-stable] · [预览版模型信息][ali-preview]

## OpenAI `/v1/decisions` 的字段

OpenAI 官方文档列出的模型是 `gpt-6-luna`。请求包含 `model`、`input` 和 1–400 项的 `questions` 数组，另有可选 `prompt_cache_key`、`prompt_cache_options`、`safety_identifier`。`input` 可为文本或包含消息及调用记录的结构化输入。问题可选 `name`，用 `instructions` 提供评估指引。`predicate` 询问命题成立的概率，`choice` 用 `choices` 数组提供带 `value` 和可选 `description` 的选项，`score` 用 `levels` 数组提供含 `label` 和可选 `description` 的有序等级。`choice.value` 支持字符串和布尔值两种独立类型。[OpenAI Decisions 请求参数][oa-decision]

响应含 `model`、`answers` 数组和 `usage`。答案按问题顺序对应，`name` 可为 `null`，单题也可返回 `type: "refusal"`。`predicate` 返回 `probability`，`choice` 返回 `choice`、`confidence` 及按 `value` 枚举的 `probabilities` 数组，`score` 返回 `score`、`confidence` 及含 `label`、整型 `value` 和 `probability` 的数组。`usage` 列出 `input_tokens`、`output_tokens`、`total_tokens` 和输入缓存、输出推理的细项。由此可见，涉及顺序、布尔选项、单题拒绝和缓存字段时，两个协议间的转换需要显式定义保留或拒绝规则。[OpenAI Decisions 返回参数][oa-decision] · [TypeSafe OpenAPI][ts-openapi]

## 阿里云内容安全与 AI 安全护栏

| 官方能力 | 已核实的调用方式与结果 |
| --- | --- |
| 百炼决策模型 | 业务调用方通过 `questions` 定义判断条件，以返回的概率和分布处理业务审核。[决策模型 API][ali-decision] |
| AI 安全护栏直接调用 | [文本审核 API 接入指南][ali-text] 使用 `TextModerationPlus`，提交 `Service` 和 JSON 字符串 `ServiceParameters`，文档列有 `query_security_check`、`response_security_check` 等服务码，并描述风险等级、风险标签及置信分。[多模态实时审核 API 接入指南][ali-multimodal] 使用 `MultiModalGuard`，支持 `query_security_check_pro`、`response_security_check_pro` 等服务码及多模态审核。 |
| 百炼工作空间接入 AI 安全护栏 | 阿里云文档目前列出华北 2（北京）工作空间集成，输入检测和输出检测可分别启用，能绑定护栏策略。新用户通过工作空间模式接入，旧 Header 模式已停止新增接入。[百炼接入 AI 安全护栏][ali-guard-workspace] |

## 待核实与 DeLens 的协议边界

- 已检查的 Sub2API 发布版、固定提交与百炼决策 API 文档均没有确认 `/v1/decisions` 作为 System One 的别名。Sub2API 的 PR 内容只证明有人提出该功能。其他分支、私有部署及未来版本需按部署版本单独核查。[Sub2API 路由][sub-route] · [Decisions 路由 PR][sub-pr-native] · [百炼 API][ali-decision]
- 百炼文档没有确认 TypeSafe 的 `box`、`assets`、multipart、实验头、结构化 `instructions`、与 TypeSafe 相同的题数限制或全部原生错误格式。已核实的共同子集可选纯文本或结构化 `state`、字符串 `instructions`、`noul`/`choice`/`score`，以及最多 16 题、`score` 2–10 级。TypeSafe 文档把单请求题数约束交给上下文长度，百炼另有 16 题硬上限。[TypeSafe API][ts-api] · [TypeSafe 题数说明][ts-questions] · [百炼 API][ali-decision]
- 文档和模拟上游单测无法确认目标业务空间的权限、实际图片兼容、错误体细节、真实账单或模型概率的跨厂商可比性。DeLens 的自定义风险分类可在请求里显式定义题号和条件，分别保存模型与规则版本，再由自身策略解释分数。涉及字节级兼容、特定阈值及省费幅度的声明，需要目标部署的原始请求响应 fixture、回归用例和实测账单。[映射单测][sub-mapping-test] · [TypeSafe 概率与置信度][ts-confidence] · [百炼返回示例][ali-decision-response]

[sub-commit]: https://github.com/Wei-Shaw/sub2api/commit/4233cc3d8018bf2f399c4c366d94067c42eb697e
[sub-release]: https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.25
[sub-route]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/server/routes/gateway.go#L199-L220
[sub-release-route]: https://github.com/Wei-Shaw/sub2api/blob/v0.2.25/backend/internal/server/routes/gateway.go#L199-L220
[sub-schema]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/pkg/typesafe/systemone.go
[sub-handler]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/handler/gateway_systemone.go
[sub-forward]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/service/gateway_systemone.go
[sub-release-forward]: https://github.com/Wei-Shaw/sub2api/blob/v0.2.25/backend/internal/service/gateway_systemone.go#L33-L61
[sub-mapping-test]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/service/gateway_systemone_test.go#L104
[sub-client]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/pkg/typesafe/client.go
[sub-audit]: https://github.com/Wei-Shaw/sub2api/blob/4233cc3d8018bf2f399c4c366d94067c42eb697e/backend/internal/service/content_moderation_typesafe.go
[sub-pr-native]: https://github.com/Wei-Shaw/sub2api/pull/8849
[sub-pr-bridge]: https://github.com/Wei-Shaw/sub2api/pull/7948
[sub-old-issue]: https://github.com/Wei-Shaw/sub2api/issues/7985
[ts-openapi]: https://api.typesafe.ai/openapi.json
[ts-api]: https://docs.typesafe.ai/api/system-one
[ts-questions]: https://docs.typesafe.ai/primitives
[ts-confidence]: https://docs.typesafe.ai/confidence
[ts-images]: https://docs.typesafe.ai/images
[oa-decision]: https://developers.openai.com/api/reference/resources/decisions/methods/create
[ali-decision]: https://help.aliyun.com/zh/model-studio/decision-model-api
[ali-decision-request]: https://help.aliyun.com/zh/model-studio/decision-model-api#dm-100
[ali-decision-response]: https://help.aliyun.com/zh/model-studio/decision-model-api#dm-300
[ali-stable]: https://help.aliyun.com/zh/model-studio/decision-model-stable
[ali-preview]: https://help.aliyun.com/zh/model-studio/decision-model-preview
[ali-text]: https://help.aliyun.com/zh/document_detail/2875414.html
[ali-multimodal]: https://help.aliyun.com/zh/document_detail/2937221.html
[ali-guard-workspace]: https://help.aliyun.com/zh/document_detail/3174422.html
