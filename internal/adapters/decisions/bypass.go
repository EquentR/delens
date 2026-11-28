package decisions

import (
	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// Coverage 回答某 Decisions 问题类型是否被已验证的 fixture 覆盖。
func (a *Adapter) Coverage(sourceType string, min fixture.Level) fixture.Coverage {
	return a.reg.Coverage(string(Protocol), sourceType, min)
}

// CanBypass 判断整个请求能否短路：每个问题都须同时满足 ADR-0007 第 2 条的三个条件，
// 且已声明的安全值能被渲染为合法答案。
func (a *Adapter) CanBypass(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) adapter.Bypass {
	_, res := a.planSafe(req, safe, min)
	return res
}

// usage 是响应的 usage 结构；短路响应使用其零值：全部为零，缓存与推理细项齐全。
type usage struct {
	InputTokens         int          `json:"input_tokens"`
	InputTokensDetails  cacheDetails `json:"input_tokens_details"`
	OutputTokens        int          `json:"output_tokens"`
	OutputTokensDetails reasoning    `json:"output_tokens_details"`
	TotalTokens         int          `json:"total_tokens"`
}

type cacheDetails struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

type reasoning struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// SafeResponse 生成安全响应：model 回显、answers 按题序、usage 为零值。
// 不满足短路条件时返回 adapter.ErrCannotBypass，绝不猜测安全值。
func (a *Adapter) SafeResponse(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) ([]byte, error) {
	answers, res := a.planSafe(req, safe, min)
	if !res.OK {
		return nil, adapter.ErrCannotBypass
	}
	raws := make([]any, 0, len(answers))
	for _, ans := range answers {
		raws = append(raws, ans.Raw)
	}
	return marshal(struct {
		Model   string `json:"model"`
		Answers []any  `json:"answers"`
		Usage   usage  `json:"usage"`
	}{Model: req.Model, Answers: raws, Usage: usage{}}), nil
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
