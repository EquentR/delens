package systemone

import (
	"encoding/json"
	"strconv"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// ToStandard 把一个 System One 答案映射为标准层结果。
//
// 注意：这是供一致性套件与安全响应往返校验使用的**最小实现**——只做形状校验（类型、
// 取值范围 [0,1]、选项/等级键与问题定义一致），不做概率和容差（OD-11 的 1e-3）、
// ordinal 并列取值等标准层细则；完整映射与逆映射（FromStandard）属于 TASK-12。
func (a *Adapter) ToStandard(req *domain.ParsedRequest, q domain.Question, ans adapter.Answer) (domain.StandardResult, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}
	d, err := defFor(defs, q)
	if err != nil {
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}

	res := domain.StandardResult{
		SourceQuestionType: d.Type,
		Kind:               kindOf(d.Type),
		Metadata:           domain.ResultMetadata{SourceProtocol: Protocol, SourceQuestionID: d.ID},
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(ans.Raw, &head) != nil || head.Type != d.Type {
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}

	switch d.Type {
	case typeNoul:
		var in struct {
			Noul *float64 `json:"noul"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Noul == nil || !inUnit(*in.Noul) {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		res.Binary = &domain.BinaryResult{Probability: *in.Noul, SourceType: typeNoul}

	case typeChoice:
		var in struct {
			Choice        *string            `json:"choice"`
			Confidence    *float64           `json:"confidence"`
			Probabilities map[string]float64 `json:"probabilities"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Choice == nil ||
			!sameKeys(in.Probabilities, d.Choices) || !allUnit(in.Probabilities) ||
			(in.Confidence != nil && !inUnit(*in.Confidence)) || !contains(d.Choices, *in.Choice) {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		choices := make([]domain.SourceChoice, 0, len(d.Choices))
		for _, c := range d.Choices {
			choices = append(choices, domain.SourceChoice{Value: c}) // 对象式协议无序，OriginalIndex 为 nil
		}
		res.Categorical = &domain.CategoricalResult{
			SelectedValue: *in.Choice, Probabilities: in.Probabilities,
			Confidence: in.Confidence, SourceChoices: choices,
		}

	case typeScore:
		var in struct {
			Score         *float64           `json:"score"`
			Confidence    *float64           `json:"confidence"`
			Legend        map[string]string  `json:"legend"`
			Probabilities map[string]float64 `json:"probabilities"`
		}
		n := len(d.Levels)
		levels := make([]string, n)
		for i := range levels {
			levels[i] = strconv.Itoa(i)
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Score == nil ||
			!(*in.Score >= 0 && *in.Score <= float64(n-1)) ||
			!sameKeys(in.Probabilities, levels) || !allUnit(in.Probabilities) ||
			(in.Confidence != nil && !inUnit(*in.Confidence)) {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		labels := in.Legend
		if labels == nil { // legend 缺失时回退到请求中的等级描述
			labels = map[string]string{}
			for i, raw := range d.Levels {
				var s string
				_ = json.Unmarshal(raw, &s)
				labels[strconv.Itoa(i)] = s
			}
		}
		res.Ordinal = &domain.OrdinalResult{
			SelectedScore: *in.Score, Probabilities: in.Probabilities, LevelLabels: labels,
			Confidence: in.Confidence, LevelCount: n, SourceScoreSemantics: domain.ScoreExpectedValue,
		}

	default:
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}
	return res, nil
}

func inUnit(f float64) bool { return f >= 0 && f <= 1 }

func allUnit(m map[string]float64) bool {
	for _, p := range m {
		if !inUnit(p) {
			return false
		}
	}
	return true
}

// sameKeys 判断 m 的键集合是否恰好等于 keys。
func sameKeys(m map[string]float64, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
