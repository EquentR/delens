# Fixture 覆盖率报告

> 本文档由 `internal/fixture` 注册表生成，反映代码库中两个协议插件的 fixture 现状。
> **所有 fixture 均为 `doc-derived`（源自官方文档示例，非真实抓包）**，
> 不构成字节级兼容的依据（信息缺口 I-01）。

| 协议       | 问题类型       | 覆盖 | 等级        | verified | pending |
|------------|----------------|------|-------------|----------|---------|
| decisions  | （协议级错误） | 否   | —           | 0        | 5       |
| decisions  | choice         | 是   | doc-derived | 5        | 0       |
| decisions  | predicate      | 是   | doc-derived | 6        | 1       |
| decisions  | score          | 是   | doc-derived | 3        | 0       |
| systemone  | （协议级错误） | 否   | —           | 1        | 5       |
| systemone  | box            | 否   | —           | 0        | 2       |
| systemone  | choice         | 是   | doc-derived | 3        | 0       |
| systemone  | noul           | 是   | doc-derived | 3        | 0       |
| systemone  | score          | 是   | doc-derived | 3        | 0       |

> `covered = 是` 的判定条件：同一（协议、问题类型）组合下，同时存在已验证（`verified`）的
> 请求 fixture 和响应 fixture，且两者的出处等级均不低于最小出处等级（此处为 `doc-derived`）。
> 覆盖判定使用 `fixture.Registry.Coverage(protocol, questionType, LevelDocDerived)`。

## 各协议说明

### System One（systemone）

- **已覆盖**：`noul`、`choice`、`score`——三种基本问题类型均有请求/响应/安全响应 fixture。
- **未覆盖**：
  - `box`（图像定位题）：需要图片能力与 `TypeSafe-Danger-Zone-Images` 请求头，
    DeLens 阶段一不支持，含 `box` 的请求以 `UNSUPPORTED_FEATURE` 透传。
  - 协议级错误体（400/413/422/429/5xx）：大部分标记为 `pending`，格式源自官方 OpenAPI，
    尚待真实响应核实（I-01）；`401` 错误体已 `verified`。

### Decisions（decisions）

- **已覆盖**：`predicate`、`choice`、`score`——三种问题类型均有请求/响应/安全响应 fixture。
  - `predicate` 组中有 1 个 `pending` fixture（图片输入 `predicate.request-image.json`，
    DeLens 以 `UNSUPPORTED_FEATURE` 透传，不解析），不影响覆盖判定。
- **未覆盖**：
  - 协议级错误体（400/401/413/429/5xx）：均标记为 `pending`，格式源自 OpenAI 官方文档，
    尚待真实响应核实（I-01）。

## 覆盖门槛与最小等级

- 当前最小出处等级：`doc-derived`（默认值，可通过配置调高为 `captured`）。
- 只要求最小等级为 `doc-derived`，三个基本类型（binary/categorical/ordinal）的等价原生类型
  均满足，可启用短路路由（`MISS_BYPASS`）。
- `fixtures.min_level` 调高为 `captured` 时，所有问题类型覆盖将失效（尚无真实抓包），
  所有请求将转为 `MISS_FORWARD`（I-01 仍开放）。

## 待研究标记（仍开放）

- **I-01**：两个协议在目标上游的真实请求/响应抓包缺失；错误体格式未完整核实。
  在 I-01 清除前，不声称字节级兼容。

- **I-02**：Decisions `predicate` 的 `confidence` 字段已按官方文档核实为 `null`；
  真实响应尚未核实，标准层 `binary.confidence` 保持可空。

> 生成依据：`fixture.Registry.Report(fixture.LevelDocDerived)` 的输出，
> 结合 `internal/adapters/systemone/testdata/fixtures/` 和
> `internal/adapters/decisions/testdata/fixtures/` 目录中的 JSON 文件手工整理。
