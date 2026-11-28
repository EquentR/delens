package systemone

import (
	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// Coverage 回答某 System One 问题类型是否被已验证的 fixture 覆盖。
func (a *Adapter) Coverage(sourceType string, min fixture.Level) fixture.Coverage {
	return a.reg.Coverage(string(Protocol), sourceType, min)
}

// CanBypass 判断整个请求能否短路：每个问题都须同时满足 ADR-0007 第 2 条的三个条件，
// 且已声明的安全值能被渲染为合法答案。
func (a *Adapter) CanBypass(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) adapter.Bypass {
	_, res := a.planSafe(req, safe, min)
	return res
}

// SafeResponse 生成安全响应：model 回显、answers 按题号、usage 为零值。
// 不满足短路条件时返回 adapter.ErrCannotBypass，绝不猜测安全值。
func (a *Adapter) SafeResponse(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) ([]byte, error) {
	answers, res := a.planSafe(req, safe, min)
	if !res.OK {
		return nil, adapter.ErrCannotBypass
	}
	items := make([]kv, 0, len(answers))
	for _, ans := range answers {
		items = append(items, kv{ans.QuestionID, ans.Raw})
	}
	return encodeObject([]kv{
		{"model", marshal(req.Model)},
		{"answers", encodeObject(items)},
		{"usage", encodeObject([]kv{
			{"input_tokens", marshal(0)},
			{"output_tokens", marshal(0)},
		})},
	}), nil
}

// planSafe 逐题检查短路条件并渲染安全答案；任一题不满足则返回对应的原因。
func (a *Adapter) planSafe(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) ([]adapter.Answer, adapter.Bypass) {
	no := func(reason domain.RouteReason, idx int) ([]adapter.Answer, adapter.Bypass) {
		return nil, adapter.Bypass{Reason: reason, QuestionIndex: idx}
	}
	if req.Passthrough {
		reason := req.PassthroughReason
		if reason == "" {
			reason = domain.ReasonUnsupportedFeature
		}
		return no(reason, -1)
	}
	if len(req.Questions) == 0 {
		return no(domain.ReasonUnparseable, -1)
	}
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return no(domain.ReasonUnparseable, -1)
	}

	answers := make([]adapter.Answer, 0, len(req.Questions))
	for _, q := range req.Questions {
		// 条件 1：请求/响应 fixture 已验证且等级足够。
		if q.Kind == "" || !a.Coverage(q.SourceType, min).Covered {
			return no(domain.ReasonUnknownQuestionType, q.Index)
		}
		// 条件 2：类型有 fixture，但没有满足等级的已验证 safe_response fixture，
		// 对应 ADR-0007 的 SAFE_VALUE_UNDECLARED（不是 UNKNOWN_QUESTION_TYPE）。
		if !a.reg.HasSafeResponse(string(Protocol), q.SourceType, min) {
			return no(domain.ReasonSafeValueUndeclared, q.Index)
		}
		// 条件 3：问题档案声明了安全值，且该值能渲染为合法答案。
		if safe == nil {
			return no(domain.ReasonSafeValueUndeclared, q.Index)
		}
		v, ok := safe.SafeValue(req.Protocol, q)
		if !ok {
			return no(domain.ReasonSafeValueUndeclared, q.Index)
		}
		ans, err := renderWith(defs, q, v)
		if err != nil {
			return no(domain.ReasonSafeValueUndeclared, q.Index)
		}
		answers = append(answers, ans)
	}
	return answers, adapter.Bypass{OK: true, QuestionIndex: -1}
}
