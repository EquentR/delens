package gateway

import (
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/snapshot"
)

// customizerAdapter 把 custom.PlanRequest/Resolve 包裹为 router.Customizer 的薄适配器，
// 并发安全（custom.PlanRequest/Resolve 本身是无状态函数，无共享写状态）。
//
// 适配规则（TASK-18 注释）：
//   - Plan 把 custom.Plan 整体存入 router.Plan.Data，路由不解读它；
//   - Resolve 从 router.Plan.Data 取回 custom.Plan 委托给 custom.Resolve；
//   - 两端的 []audit.QuestionResult 类型相同，直接传递。
type customizerAdapter struct{}

var _ router.Customizer = customizerAdapter{}

// Plan 实现 router.Customizer：委托给 custom.PlanRequest。
// 若无可注入分类，返回 Request 为 nil 的空计划（约定：路由使用原请求）。
func (customizerAdapter) Plan(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	snap *snapshot.Snapshot,
) (router.Plan, error) {
	p, err := custom.PlanRequest(ad, req, snap)
	if err != nil {
		return router.Plan{}, err
	}
	return router.Plan{
		Request:  p.Request,
		Injected: p.Injected,
		Skipped:  p.Skipped,
		Data:     p, // 把 custom.Plan 整体存入 Data，供 Resolve 使用
	}, nil
}

// Resolve 实现 router.Customizer：从 router.Plan.Data 取出 custom.Plan 并委托给 custom.Resolve。
func (customizerAdapter) Resolve(
	ad adapter.ProtocolAdapter,
	original *domain.ParsedRequest,
	plan router.Plan,
	upstreamBody []byte,
) (router.Resolution, error) {
	var cp custom.Plan
	if plan.Data != nil {
		var ok bool
		cp, ok = plan.Data.(custom.Plan)
		if !ok {
			return router.Resolution{}, fmt.Errorf(
				"router.Plan.Data 类型不符，期望 custom.Plan，实际为 %T", plan.Data,
			)
		}
	}
	out, err := custom.Resolve(ad, original, cp, upstreamBody)
	if err != nil {
		return router.Resolution{}, err
	}
	return router.Resolution{Body: out.Body, Results: out.Results}, nil
}
