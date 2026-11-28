package decisions

import (
	"encoding/json"
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 本文件是 Decisions 与通用风险标准层之间的双向映射（TASK-12，ADR-0005）：
//
//   - ToStandard（入映射）：predicate → binary、choice → categorical、score → ordinal；
//   - FromStandard（出映射）：StandardResult → Decisions 答案，用于跨协议往返。
//
// 两点事实均已对照官方文档核实（doc-derived，非真实抓包，I-01 仍开放）：
//   - predicate 答案只有 type、name、probability，没有 confidence（I-02），
//     BinaryResult.Confidence 恒为 nil；
//   - score 的 score 字段是各等级索引的概率加权期望（官方指南示例 1.1 = 0.7×1 + 0.2×2），
//     可为小数，不是"选中的整数等级"。概率分布是标准层的权威表示，选中等级需要时由
//     domain.Argmax 从分布导出。

// malformed 构造包装 adapter.ErrMalformedAnswer 的错误。消息只含结构性说明与数量，
// 不含选项值、等级标签等来自调用方请求的内容（敏感原文不写入日志）。
func malformed(format string, args ...any) error {
	return fmt.Errorf("%w：%s", adapter.ErrMalformedAnswer, fmt.Sprintf(format, args...))
}

// distErr 把分布校验错误同时标记为 adapter.ErrMalformedAnswer 与 domain.ErrMalformedDistribution。
func distErr(err error) error {
	return fmt.Errorf("%w：%w", adapter.ErrMalformedAnswer, err)
}

// ToStandard 把一个 Decisions 答案映射为标准层结果。
//
// 校验（任一失败都返回包装 adapter.ErrMalformedAnswer 的错误）：答案类型与问题一致（refusal
// 除外，它映射为 Refusal）；predicate 概率在 [0,1]；choice 的选中值与每个概率项的 value 都在
// 请求的选项集合内（字符串 "true" 与布尔 true 是不同选项）、每个选项恰出现一次、序列化键不冲突；
// score 恰有 n 项（n 为请求的等级数）、value 为 0..n-1 的整数且不重复；概率各项在 [0,1] 且
// 和与 1 的差不超过 domain.ProbabilityTolerance（1e-3）；confidence 在 choice、score 上必填且在
// [0,1]；score 在 [0, n-1]。
//
// 保留方式：概率按上游原值保留（容差内不改写）；choice 的选中值保持原始类型（string 或 bool），
// sourceChoices 以请求中的选项顺序与类型为准，并记录 OriginalIndex；score 的 SelectedScore 保留
// 上游报告的期望值原值，不与分布交叉核对（不对上游取整行为作假设）；等级标签取自请求。
func (a *Adapter) ToStandard(req *domain.ParsedRequest, q domain.Question, ans adapter.Answer) (domain.StandardResult, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return domain.StandardResult{}, malformed("请求体中的问题定义无法解析")
	}
	d, err := defFor(defs, q)
	if err != nil {
		return domain.StandardResult{}, malformed("答案对应的问题不在请求中")
	}
	var head answerHead
	if json.Unmarshal(ans.Raw, &head) != nil {
		return domain.StandardResult{}, malformed("答案不是 JSON 对象")
	}

	res := domain.StandardResult{
		SourceQuestionType: d.Type,
		Kind:               kindOf(d.Type),
		Metadata:           domain.ResultMetadata{SourceProtocol: Protocol, SourceQuestionID: q.ID},
	}
	if head.Type == typeRefusal {
		res.Kind = ""
		res.Refusal = &domain.Refusal{}
		return res, nil
	}
	if head.Type != d.Type {
		return domain.StandardResult{}, malformed("答案类型与问题类型不一致")
	}

	switch d.Type {
	case typePredicate:
		var in struct {
			Probability *float64 `json:"probability"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Probability == nil {
			return domain.StandardResult{}, malformed("probability 缺失或类型错误")
		}
		if !inUnit(*in.Probability) {
			return domain.StandardResult{}, malformed("probability 不在 [0,1] 内")
		}
		// 不读取 confidence：predicate 没有该字段（I-02）。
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
		if json.Unmarshal(ans.Raw, &in) != nil {
			return domain.StandardResult{}, malformed("choice 答案不是合法对象")
		}
		if in.Confidence == nil || !inUnit(*in.Confidence) {
			return domain.StandardResult{}, malformed("confidence 缺失或不在 [0,1] 内")
		}
		if !containsValue(d.Choices, in.Choice) {
			return domain.StandardResult{}, malformed("choice 不在请求的选项集合内")
		}
		if len(in.Probabilities) != len(d.Choices) {
			return domain.StandardResult{}, malformed("probabilities 项数 %d 与请求的选项数 %d 不一致", len(in.Probabilities), len(d.Choices))
		}
		probs := make(map[string]float64, len(d.Choices))
		for _, p := range in.Probabilities {
			if p.Probability == nil || !containsValue(d.Choices, p.Value) {
				return domain.StandardResult{}, malformed("probabilities 含缺失的概率或不在请求选项集合内的 value")
			}
			key, err := domain.OptionKey(p.Value)
			if err != nil {
				return domain.StandardResult{}, malformed("probabilities 的 value 无法序列化为键")
			}
			if _, dup := probs[key]; dup {
				return domain.StandardResult{}, malformed("probabilities 中同一选项出现多次，或序列化后的键冲突")
			}
			probs[key] = *p.Probability
		}
		if _, err := domain.NormalizeMap(probs); err != nil {
			return domain.StandardResult{}, distErr(err)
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
		if json.Unmarshal(ans.Raw, &in) != nil || in.Score == nil {
			return domain.StandardResult{}, malformed("score 缺失或类型错误")
		}
		if !(*in.Score >= 0 && *in.Score <= float64(n-1)) {
			return domain.StandardResult{}, malformed("score 不在 [0,%d] 内", n-1)
		}
		if in.Confidence == nil || !inUnit(*in.Confidence) {
			return domain.StandardResult{}, malformed("confidence 缺失或不在 [0,1] 内")
		}
		if len(in.Probabilities) != n {
			return domain.StandardResult{}, malformed("probabilities 项数 %d 与请求的等级数 %d 不一致", len(in.Probabilities), n)
		}
		probs := make(map[string]float64, n)
		for _, p := range in.Probabilities {
			if p.Value == nil || p.Probability == nil || !isInteger(*p.Value) || *p.Value < 0 || *p.Value >= float64(n) {
				return domain.StandardResult{}, malformed("probabilities 含缺失的概率或不在 0..%d 的等级索引", n-1)
			}
			key := fmt.Sprint(int(*p.Value))
			if _, dup := probs[key]; dup {
				return domain.StandardResult{}, malformed("probabilities 中等级索引重复")
			}
			probs[key] = *p.Probability
		}
		ordered, err := domain.LevelProbabilities(probs, n)
		if err != nil {
			return domain.StandardResult{}, distErr(err)
		}
		if _, err := domain.Normalize(ordered); err != nil {
			return domain.StandardResult{}, distErr(err)
		}
		labels := make(map[string]string, n)
		for i, l := range d.Levels {
			labels[fmt.Sprint(i)] = l
		}
		res.Ordinal = &domain.OrdinalResult{
			SelectedScore: *in.Score, Probabilities: probs, LevelLabels: labels,
			Confidence: in.Confidence, LevelCount: n, SourceScoreSemantics: domain.ScoreExpectedValue,
		}

	default:
		return domain.StandardResult{}, malformed("问题类型不支持映射")
	}
	return res, nil
}

// FromStandard 把标准层结果映射为问题 q 的 Decisions 答案（出映射），用于跨协议往返：
// 例如 System One 的答案经 ToStandard 后，渲染为 Decisions 的答案。它不是 adapter.ProtocolAdapter
// 的方法——不依赖插件状态，且不改变接口（接口的 Render 面向 StandardValue 安全值模板）。
//
// 规则：
//   - binary → predicate：只输出概率，丢弃置信度（predicate 没有 confidence，I-02）；
//   - categorical → choice：选项集合、数组顺序与值类型（string 或 bool）以请求中的问题定义为准；
//     结果的概率键必须恰等于请求选项经 domain.OptionKey 序列化后的集合，选中值按键找到对应选项并
//     恢复其原始类型；概率原样输出；
//   - ordinal → score：score 一律由分布重算（归一化后的加权期望 domain.ExpectedScore，可为小数），
//     不使用结果里记录的 SelectedScore；标签取自请求；LevelCount 必须等于请求的等级数；
//   - confidence 缺失时采用 DeLens 约定值 1（Decisions 要求 choice、score 带 confidence；该值与
//     Render 一致，不代表模型置信度，置信度缺失的处理策略仍属待确认，见研究文档 §6.3）；
//   - refusal → {"type":"refusal","name":…}，Reason 是审计信息，不写入协议答案。
//
// 结果与问题定义不符（类型、选项集合、等级数、概率和超容差等）返回包装 adapter.ErrMalformedAnswer
// 的错误。
func FromStandard(req *domain.ParsedRequest, q domain.Question, res domain.StandardResult) (adapter.Answer, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return adapter.Answer{}, malformed("请求体中的问题定义无法解析")
	}
	d, err := defFor(defs, q)
	if err != nil {
		return adapter.Answer{}, malformed("目标问题不在请求中")
	}

	var raw json.RawMessage
	if res.Refusal != nil {
		raw = marshal(refusalAnswer{Type: typeRefusal, Name: nameOf(d)})
		return adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: raw}, nil
	}
	kind := kindOf(d.Type)
	switch {
	case kind == "":
		return adapter.Answer{}, malformed("问题类型不支持渲染")
	case res.Kind != kind:
		return adapter.Answer{}, malformed("标准类型 %q 与问题类型 %q 不符", res.Kind, d.Type)
	}

	switch d.Type {
	case typePredicate:
		b := res.Binary
		if b == nil {
			return adapter.Answer{}, malformed("缺少 binary 载荷")
		}
		if !inUnit(b.Probability) {
			return adapter.Answer{}, malformed("binary 概率不在 [0,1] 内")
		}
		raw = marshal(predicateAnswer{Type: typePredicate, Name: nameOf(d), Probability: b.Probability})

	case typeChoice:
		c := res.Categorical
		if c == nil {
			return adapter.Answer{}, malformed("缺少 categorical 载荷")
		}
		keys := make([]string, len(d.Choices))
		seen := make(map[string]bool, len(d.Choices))
		for i, opt := range d.Choices {
			k, err := domain.OptionKey(opt)
			if err != nil || seen[k] {
				return adapter.Answer{}, malformed("目标问题的选项无法序列化为唯一的键")
			}
			keys[i], seen[k] = k, true
		}
		if len(c.Probabilities) != len(keys) {
			return adapter.Answer{}, malformed("概率键数量 %d 与请求的选项数 %d 不一致", len(c.Probabilities), len(keys))
		}
		for _, k := range keys {
			if _, ok := c.Probabilities[k]; !ok {
				return adapter.Answer{}, malformed("概率键与请求的选项集合不一致")
			}
		}
		selKey, err := domain.OptionKey(c.SelectedValue)
		if err != nil || !seen[selKey] {
			return adapter.Answer{}, malformed("选中值不在请求的选项集合内")
		}
		if _, err := domain.NormalizeMap(c.Probabilities); err != nil {
			return adapter.Answer{}, distErr(err)
		}
		conf, err := confidenceOrDefault(c.Confidence)
		if err != nil {
			return adapter.Answer{}, err
		}
		var selected any
		probs := make([]choiceProbability, 0, len(keys))
		for i, opt := range d.Choices {
			if keys[i] == selKey {
				selected = opt // 取请求中的原始类型，布尔选项恢复为布尔
			}
			probs = append(probs, choiceProbability{Value: opt, Probability: c.Probabilities[keys[i]]})
		}
		raw = marshal(choiceAnswer{Type: typeChoice, Name: nameOf(d), Choice: selected, Confidence: conf, Probabilities: probs})

	case typeScore:
		o := res.Ordinal
		if o == nil {
			return adapter.Answer{}, malformed("缺少 ordinal 载荷")
		}
		n := len(d.Levels)
		if o.LevelCount != n {
			return adapter.Answer{}, malformed("结果等级数 %d 与请求的等级数 %d 不一致", o.LevelCount, n)
		}
		ordered, err := domain.LevelProbabilities(o.Probabilities, n)
		if err != nil {
			return adapter.Answer{}, distErr(err)
		}
		norm, err := domain.Normalize(ordered)
		if err != nil {
			return adapter.Answer{}, distErr(err)
		}
		conf, err := confidenceOrDefault(o.Confidence)
		if err != nil {
			return adapter.Answer{}, err
		}
		probs := make([]scoreProbability, 0, n)
		for i, label := range d.Levels {
			probs = append(probs, scoreProbability{Value: i, Label: label, Probability: ordered[i]})
		}
		raw = marshal(scoreAnswer{Type: typeScore, Name: nameOf(d), Score: domain.ExpectedScore(norm), Confidence: conf, Probabilities: probs})
	}
	return adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: raw}, nil
}

// confidenceOrDefault 返回出映射使用的 confidence：缺失时为 DeLens 约定值 1。
func confidenceOrDefault(c *float64) (float64, error) {
	if c == nil {
		return 1, nil
	}
	if !inUnit(*c) {
		return 0, malformed("confidence 不在 [0,1] 内")
	}
	return *c, nil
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
