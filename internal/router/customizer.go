package router

import (
	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/snapshot"
)

// Plan 是一次请求的注入计划，由 Customizer.Plan 产生，原样交还给 Customizer.Resolve。
type Plan struct {
	// Request 是实际发给上游的请求（Raw 为已注入的请求体，Questions 含追加的注入题）。
	// 为 nil 表示没有改写，直接使用原请求。
	Request *domain.ParsedRequest
	// Injected 是本次实际注入的分类 code（按注入顺序）。它们的降级策略参与聚合（OD-06）。
	Injected []string
	// Skipped 是因题数预算被跳过的启用分类 code（ADR-0007 第 3 条）。非空时路由原因码记为
	// INJECTION_SKIPPED，审计事件按长期保留（OD-05）。
	Skipped []string
	// Custom 是底层注入计划（含分类回填映射等私有状态），路由不解释、不修改，
	// 原样交还给 Resolve。类型具体化（不再是 any），编译期保证一致。
	Custom custom.Plan
}

// Resolution 是上游响应经解析、映射与回填后的结果。
type Resolution struct {
	// Body 是返回给调用方的响应体：注入题答案已剥离，调用方答案按原序；
	// 回填触发时对应答案已被覆盖，未触发时逐字不变。
	Body []byte
	// Results 是各自定义分类的结果摘要（不含原文），原样写入审计事件的 question_results。
	// 单个分类的答案异常由 Customizer 按该分类的策略处理（open 视为未触发、close 视为触发，
	// 并在对应元素标记 Degraded），不使整个请求降级（ADR-0007 第 4 条）。
	Results []audit.QuestionResult
}

// Customizer 是路由向 TASK-14 的 custom 包要求的能力，由路由（消费方）定义：
// 注入、上游响应解析、映射与回填都在它背后，路由只关心“发什么、回什么、审计什么”。
// 它与 plan TASK-14 的 custom.Plan / custom.Resolve 一一对应，装配层（TASK-18）做一层薄适配即可。
// 实现必须并发安全，且不得修改入参。
//
// 调用约定：
//   - 仅当决策为“注入”（HIT_UPSTREAM 或 MISS_SAMPLED_UPSTREAM 且请求未被透传）时才会调用，
//     透传、转发与短路都不会调用 Plan，也不会调用 Resolve。
//   - Plan 与 Resolve 看到的是同一次请求的同一份快照，因此热更新（含分类变更）不会让一次请求
//     混用新旧分类。
//   - Plan 返回错误或 Resolve 返回错误，路由都把它当作该请求的上游失败，按聚合策略降级
//     （UPSTREAM_FALLBACK，原因记为 plan_error / resolve_error）；单个分类的异常不应以错误返回。
//   - 上游返回 4xx（调用方错误）与调用方取消时不调用 Resolve。
type Customizer interface {
	// Plan 依据快照中启用的分类，为 req 制定注入计划（通常经 ad.Inject 渲染并追加注入题）。
	// 没有可注入的分类时应返回 Request 为 nil（或与 req 相同）的空计划。
	Plan(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (Plan, error)
	// Resolve 解析上游响应 upstreamBody：分离调用方答案与注入答案，把注入答案映射到标准层，
	// 按回填映射覆盖调用方答案，并剥离注入题。original 是调用方的原请求（回填只能作用于它的问题），
	// plan 是 Plan 的返回值。
	Resolve(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, plan Plan, upstreamBody []byte) (Resolution, error)
}

// GroupCustomizer 是支持按调用方策略组过滤注入分类并切换注入模式的扩展定制器接口。
type GroupCustomizer interface {
	PlanForGroup(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot, groupID *int64) (Plan, error)
	PlanAlwaysOnlyForGroup(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot, groupID *int64) (Plan, error)
}

// AlwaysInjectCustomizer 是 Customizer 的可选扩展：在未命中规则且未采样（MISS_FORWARD）时，
// 仅针对开启 always_inject 的分类制定注入计划。未实现该接口的 Customizer 退回调用 Plan。
type AlwaysInjectCustomizer interface {
	PlanAlwaysOnly(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (Plan, error)
}

// NopCustomizer 是什么都不做的默认实现：不注入、不回填，上游响应原样返回。
// TASK-14 的 custom 包接入前用它保证路由可独立运行。
type NopCustomizer struct{}

var (
	_ Customizer             = NopCustomizer{}
	_ AlwaysInjectCustomizer = NopCustomizer{}
)

// Plan 实现 Customizer：不改写请求（返回 Request 为 nil 的空计划，路由直接使用原请求，
// 与 Customizer.Plan 约定的"nil 表示没有改写"一致）。
func (NopCustomizer) Plan(_ adapter.ProtocolAdapter, _ *domain.ParsedRequest, _ *snapshot.Snapshot) (Plan, error) {
	return Plan{}, nil
}

// PlanAlwaysOnly 实现 AlwaysInjectCustomizer：不改写请求。
func (NopCustomizer) PlanAlwaysOnly(_ adapter.ProtocolAdapter, _ *domain.ParsedRequest, _ *snapshot.Snapshot) (Plan, error) {
	return Plan{}, nil
}

// Resolve 实现 Customizer：原样返回上游响应体。
func (NopCustomizer) Resolve(_ adapter.ProtocolAdapter, _ *domain.ParsedRequest, _ Plan, upstreamBody []byte) (Resolution, error) {
	return Resolution{Body: upstreamBody}, nil
}
