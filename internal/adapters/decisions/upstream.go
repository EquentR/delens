package decisions

import (
	"encoding/json"
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// answerHead 是任何答案都带有的头部字段。
type answerHead struct {
	Type string  `json:"type"`
	Name *string `json:"name"`
}

// matches 判断答案是否对应问题 q：名称按 name 回显规则一致，类型一致或为 refusal。
func (h answerHead) matches(q domain.Question) bool {
	if q.ID == "" {
		if h.Name != nil && *h.Name != "" {
			return false
		}
	} else if h.Name == nil || *h.Name != q.ID {
		return false
	}
	return q.SourceType == "" || h.Type == q.SourceType || h.Type == "refusal"
}

// ParseUpstream 解析上游响应：answers 与问题一一按序对应，调用方答案与注入答案分离。
// 调用方答案缺失、多余或与问题不符返回错误；注入答案缺失或不符只是不出现在 Injected 中，
// 由调用方按分类策略处理（ADR-0007 第 4 条）。
func (a *Adapter) ParseUpstream(req *domain.ParsedRequest, body []byte) (*adapter.UpstreamAnswers, error) {
	var env struct {
		Answers []json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("上游响应不是合法 JSON 对象：%w", err)
	}
	if env.Answers == nil {
		return nil, fmt.Errorf("上游响应缺少 answers")
	}
	if len(env.Answers) > len(req.Questions) {
		return nil, fmt.Errorf("上游答案数 %d 多于问题数 %d", len(env.Answers), len(req.Questions))
	}

	out := &adapter.UpstreamAnswers{Injected: map[string]adapter.Answer{}}
	for _, q := range req.Questions {
		if q.Index >= len(env.Answers) {
			if q.Injected {
				continue
			}
			return nil, fmt.Errorf("调用方问题 %d 缺少答案", q.Index)
		}
		var head answerHead
		bad := json.Unmarshal(env.Answers[q.Index], &head) != nil || !head.matches(q)
		if bad {
			if q.Injected {
				continue
			}
			return nil, fmt.Errorf("第 %d 个答案与问题不符（题序、名称或类型）", q.Index)
		}
		ans := adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: env.Answers[q.Index]}
		if q.Injected {
			out.Injected[q.ID] = ans
		} else {
			out.Caller = append(out.Caller, ans)
		}
	}
	return out, nil
}

// Assemble 组装返回给调用方的响应：剥离全部注入题答案，调用方答案按原序、原数量保留；
// model、usage（含缓存与推理细项）及其他顶层字段原样透传。overrides 的键是题序下标，
// 只能覆盖调用方问题。
func (a *Adapter) Assemble(req *domain.ParsedRequest, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	return a.AssembleReplaced(req, req, nil, upstreamBody, overrides)
}

// AssembleReplaced 按调用方原请求 original 的题序组装最终响应：被替换的原题必须由 overrides 提供，
// 未替换的原题从 upstreamBody 的调用方答案中按序取出（允许被 overrides 覆盖），注入题答案全部剥离。
func (a *Adapter) AssembleReplaced(original, upstream *domain.ParsedRequest, excludedCallerIndices []int, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	for idx, o := range overrides {
		if idx < 0 || idx >= len(original.Questions) || original.Questions[idx].Injected {
			return nil, fmt.Errorf("覆盖下标 %d 不是调用方问题", idx)
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(o.Raw, &obj) != nil {
			return nil, fmt.Errorf("覆盖下标 %d 的答案不是合法 JSON 对象", idx)
		}
	}
	excluded := make(map[int]struct{}, len(excludedCallerIndices))
	for _, idx := range excludedCallerIndices {
		if idx < 0 || idx >= len(original.Questions) || original.Questions[idx].Injected {
			return nil, fmt.Errorf("被替换下标 %d 不是调用方问题", idx)
		}
		if _, ok := overrides[idx]; !ok {
			return nil, fmt.Errorf("被替换的调用方问题 %d 缺少合成答案", idx)
		}
		excluded[idx] = struct{}{}
	}
	ua, err := a.ParseUpstream(upstream, upstreamBody)
	if err != nil {
		return nil, err
	}

	callerQs := original.CallerQuestions()
	if len(ua.Caller) != len(callerQs)-len(excluded) {
		return nil, fmt.Errorf("上游返回的未替换调用方答案数 %d 与期望 %d 不符", len(ua.Caller), len(callerQs)-len(excluded))
	}

	answers := make([]json.RawMessage, 0, len(callerQs))
	ci := 0
	for _, q := range callerQs {
		if _, wasExcluded := excluded[q.Index]; wasExcluded {
			answers = append(answers, overrides[q.Index].Raw)
			continue
		}
		raw := ua.Caller[ci].Raw
		ci++
		if o, ok := overrides[q.Index]; ok {
			raw = o.Raw
		}
		answers = append(answers, raw)
	}
	return replaceTopField(upstreamBody, "answers", marshal(answers))
}
