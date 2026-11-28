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
