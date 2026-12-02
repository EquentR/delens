# ADR-0002：短路响应必须基于协议 fixture

- 状态：已接受
- 日期：2026-11-28

## 背景

原方案希望对未命中请求直接生成安全响应以节省上游 Token，但 `questions` 的类型和值域可能随上游协议版本变化。按字段名猜测会造成调用方解析失败或产生错误的安全结论。

## 决策

只对已有协议 fixture 覆盖的 question 类型启用短路。fixture 包含请求片段、响应字段、类型和值域以及错误语义。请求含未知类型时转上游并记录告警。fixture 变更必须经过协议测试。

## 后果

短路覆盖率会随 fixture 建设逐步扩大。省费率不能在 fixture 完成前按理论值承诺，但兼容性风险可被测试发现。

## 附录 A：Fixture 格式与出处等级（2026-11-28，OD-10）

- fixture 为带 `provenance` 的 JSON 文档，必须记录出处等级：`captured`（脱敏真实请求/响应）或 `doc-derived`（源自官方文档示例）；未核实的 fixture 标为 `pending`，不计入覆盖率。
- 配置项 `fixtures.min_level`（环境变量 `DELENS_FIXTURES_MIN_LEVEL` 或 YAML `fixtures.min_level`）决定短路所需的最低出处等级，默认 `doc-derived`，可调为 `captured`。
- 基于 `doc-derived` 的 fixture 不构成字节级兼容或省费率的依据，文档与对外沟通中不得据此承诺。
