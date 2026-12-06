package gateway

import (
	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/snapshot"
)

// customizerAdapter 把 custom.PlanRequest*/Resolve 包裹为 router.Customizer / GroupCustomizer 的薄适配器，
// 并发安全（custom 包函数无共享可变状态）。
type customizerAdapter struct{}

var (
	_ router.Customizer             = customizerAdapter{}
	_ router.AlwaysInjectCustomizer = customizerAdapter{}
	_ router.GroupCustomizer        = customizerAdapter{}
)

func toRouterPlan(p custom.Plan) router.Plan {
	return router.Plan{
		Request:  p.Request,
		Injected: p.Injected,
		Skipped:  p.Skipped,
		Custom:   p,
	}
}

func (customizerAdapter) Plan(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	snap *snapshot.Snapshot,
) (router.Plan, error) {
	p, err := custom.PlanRequest(ad, req, snap)
	if err != nil {
		return router.Plan{}, err
	}
	return toRouterPlan(p), nil
}

func (customizerAdapter) PlanAlwaysOnly(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	snap *snapshot.Snapshot,
) (router.Plan, error) {
	p, err := custom.PlanRequestAlwaysOnly(ad, req, snap)
	if err != nil {
		return router.Plan{}, err
	}
	return toRouterPlan(p), nil
}

func (customizerAdapter) PlanForGroup(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	snap *snapshot.Snapshot,
	groupID *int64,
) (router.Plan, error) {
	p, err := custom.PlanRequestForGroup(ad, req, snap, groupID)
	if err != nil {
		return router.Plan{}, err
	}
	return toRouterPlan(p), nil
}

func (customizerAdapter) PlanAlwaysOnlyForGroup(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	snap *snapshot.Snapshot,
	groupID *int64,
) (router.Plan, error) {
	p, err := custom.PlanRequestAlwaysOnlyForGroup(ad, req, snap, groupID)
	if err != nil {
		return router.Plan{}, err
	}
	return toRouterPlan(p), nil
}

func (customizerAdapter) Resolve(
	ad adapter.ProtocolAdapter,
	original *domain.ParsedRequest,
	plan router.Plan,
	upstreamBody []byte,
) (router.Resolution, error) {
	out, err := custom.Resolve(ad, original, plan.Custom, upstreamBody)
	if err != nil {
		return router.Resolution{}, err
	}
	return router.Resolution{Body: out.Body, Results: out.Results}, nil
}
