// Package router 实现与 HTTP 无关的路由引擎（规格 §2.5、§2.7、§4.2，ADR-0007）。
//
// 分三层，依赖逐层加深：
//
//   - Decide：纯函数。输入规则匹配结果、抽取截断标志、透传标志与原因、插件的短路判定、
//     fixtures.min_level、采样器与快照状态，输出路由状态、原因码，以及“是否注入”“是否调用上游”。
//   - 降级策略（policy.go）：聚合注入分类与命中规则关联分类的策略（OD-06），分类策略通过消费方
//     定义的 CategoryPolicies 小接口获取，不依赖 risk 的内部结构。
//   - Router.Handle：编排层。抽取、匹配、决策、调用上游、降级、构造审计事件并交给 audit.Recorder。
//     注入、上游响应解析与回填不在本包实现，而经小接口 Customizer 交给 TASK-14 的 custom 包。
//
// 本包不 import Gin，不 import 任何 adapters/*，也不 import risk 与 rules（经 snapshot 访问）。
// 协议差异只通过 adapter.ProtocolAdapter 进入。
package router
