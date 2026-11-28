package decisions

import (
	"encoding/json"
	"strconv"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// valueKey 把选项值序列化为标准层 Probabilities 的键。
func valueKey(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// ToStandard 把一个 Decisions 答案映射为标准层结果。
//
// 注意：这是供一致性套件与安全响应往返校验使用的**最小实现**——只做形状校验（类型、
// 取值范围 [0,1]、选项/等级集合与问题定义一致），不做概率和容差（OD-11 的 1e-3）、
// ordinal 取最高概率等级等标准层细则；完整映射与逆映射（FromStandard）属于 TASK-12。
//
// 两点事实供 TASK-12 参考（均已对照官方文档核实）：
//   - predicate 答案没有 confidence（I-02），BinaryResult.Confidence 恒为 nil；
//   - score 的 score 字段是各等级索引的概率加权期望（可为小数，如 1.1），不是"选中的整数
//     等级"，因此 SourceScoreSemantics 为 ScoreExpectedValue，SelectedScore 在此保留原始值。
func (a *Adapter) ToStandard(req *domain.ParsedRequest, q domain.Question, ans adapter.Answer) (domain.StandardResult, error) {
	malformed := domain.StandardResult{}
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return malformed, adapter.ErrMalformedAnswer
	}
	d, err := defFor(defs, q)
	if err != nil {
		return malformed, adapter.ErrMalformedAnswer
	}
	var head answerHead
	if json.Unmarshal(ans.Raw, &head) != nil {
		return malformed, adapter.ErrMalformedAnswer
	}

	res := domain.StandardResult{
		SourceQuestionType: d.Type,
		Kind:               kindOf(d.Type),
		Metadata:           domain.ResultMetadata{SourceProtocol: Protocol, SourceQuestionID: q.ID},
	}
	if head.Type == "refusal" {
		res.Kind = ""
		res.Refusal = &domain.Refusal{}
		return res, nil
	}
	if head.Type != d.Type {
		return malformed, adapter.ErrMalformedAnswer
	}

	switch d.Type {
	case typePredicate:
		var in struct {
			Probability *float64 `json:"probability"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Probability == nil || !inUnit(*in.Probability) {
			return malformed, adapter.ErrMalformedAnswer
		}
		res.Binary = &domain.BinaryResult{Probability: *in.Probability, SourceType: typePredicate}

	case typeChoice:
		var in struct {
			Choice        any      `json:"choice"`
			Confidence    *float64 `json:"confidence"`
			Probabilities []struct {
				Value       any      `json:"value"`
				Probability *float64 `json:"probability"`
			} `json:"probabilities"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Confidence == nil || !inUnit(*in.Confidence) ||
			len(in.Probabilities) != len(d.Choices) || !containsValue(d.Choices, in.Choice) {
			return malformed, adapter.ErrMalformedAnswer
		}
		probs := make(map[string]float64, len(d.Choices))
		for _, p := range in.Probabilities {
			key := valueKey(p.Value)
			_, dup := probs[key]
			if p.Probability == nil || !inUnit(*p.Probability) || !containsValue(d.Choices, p.Value) || dup {
				return malformed, adapter.ErrMalformedAnswer
			}
			probs[key] = *p.Probability
		}
		if len(probs) != len(d.Choices) { // 序列化后的键相撞（如字符串 "true" 与布尔 true 并存）
			return malformed, adapter.ErrMalformedAnswer
		}
		choices := make([]domain.SourceChoice, 0, len(d.Choices))
		for i, c := range d.Choices {
			idx := i
			choices = append(choices, domain.SourceChoice{Value: c, OriginalIndex: &idx})
		}
		res.Categorical = &domain.CategoricalResult{
			SelectedValue: in.Choice, Probabilities: probs, Confidence: in.Confidence, SourceChoices: choices,
		}

	case typeScore:
		var in struct {
			Score         *float64 `json:"score"`
			Confidence    *float64 `json:"confidence"`
			Probabilities []struct {
				Value       *float64 `json:"value"`
				Probability *float64 `json:"probability"`
			} `json:"probabilities"`
		}
		n := len(d.Levels)
		if json.Unmarshal(ans.Raw, &in) != nil || in.Score == nil || !(*in.Score >= 0 && *in.Score <= float64(n-1)) ||
			in.Confidence == nil || !inUnit(*in.Confidence) || len(in.Probabilities) != n {
			return malformed, adapter.ErrMalformedAnswer
		}
		probs := make(map[string]float64, n)
		for _, p := range in.Probabilities {
			if p.Value == nil || p.Probability == nil || !inUnit(*p.Probability) ||
				!isInteger(*p.Value) || *p.Value < 0 || *p.Value >= float64(n) {
				return malformed, adapter.ErrMalformedAnswer
			}
			key := strconv.Itoa(int(*p.Value))
			if _, dup := probs[key]; dup {
				return malformed, adapter.ErrMalformedAnswer
			}
			probs[key] = *p.Probability
		}
		labels := make(map[string]string, n)
		for i, l := range d.Levels {
			labels[strconv.Itoa(i)] = l
		}
		res.Ordinal = &domain.OrdinalResult{
			SelectedScore: *in.Score, Probabilities: probs, LevelLabels: labels,
			Confidence: in.Confidence, LevelCount: n, SourceScoreSemantics: domain.ScoreExpectedValue,
		}

	default:
		return malformed, adapter.ErrMalformedAnswer
	}
	return res, nil
}

// containsValue 判断 values 中是否含 v（string 与 bool 按类型区分）。
func containsValue(values []any, v any) bool {
	switch v.(type) {
	case string, bool:
	default:
		return false
	}
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}
