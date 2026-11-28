package systemone

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 本文件是 System One 与通用风险标准层之间的双向映射（TASK-12，ADR-0005）：
//
//   - ToStandard（入映射）：noul → binary、choice → categorical、score → ordinal；
//   - FromStandard（出映射）：StandardResult → System One 答案，用于跨协议往返。
//
// 概率分布是标准层的权威表示。score 字段是各等级索引的概率加权期望（TypeSafe OpenAPI 示例
// 1.7 = 1×0.1 + 2×0.8），不是选中的整数等级；选中等级需要时由 domain.Argmax 从分布导出。
// 信息缺口 I-01（无真实抓包）、I-04（等级数范围）、I-06（跨协议语义对齐的业务验证）仍开放，
// 本映射只对已核实的文档与 fixture 负责，不承诺字节级兼容。

// malformed 构造包装 adapter.ErrMalformedAnswer 的错误。消息只含结构性说明与数量，
// 不含选项名、等级描述等来自调用方请求的内容（敏感原文不写入日志）。
func malformed(format string, args ...any) error {
	return fmt.Errorf("%w：%s", adapter.ErrMalformedAnswer, fmt.Sprintf(format, args...))
}

// distErr 把分布校验错误同时标记为 adapter.ErrMalformedAnswer 与 domain.ErrMalformedDistribution。
func distErr(err error) error {
	return fmt.Errorf("%w：%w", adapter.ErrMalformedAnswer, err)
}

// ToStandard 把一个 System One 答案映射为标准层结果。
//
// 校验（任一失败都返回包装 adapter.ErrMalformedAnswer 的错误）：答案类型与问题一致；noul 概率
// 在 [0,1]；choice 的选中值与概率键都在请求的选项集合内、概率键集合恰等于选项集合；
// score 的概率键恰为 0..n-1（n 为请求的等级数）；概率各项在 [0,1] 且和与 1 的差不超过
// domain.ProbabilityTolerance（1e-3）；confidence（若有）在 [0,1]；score 在 [0, n-1]。
//
// 保留方式：概率按上游原值保留（容差内不改写）；choice 的 sourceChoices 按请求书写顺序记录且
// 无 OriginalIndex（对象式协议无序）；score 的 SelectedScore 保留上游报告的期望值原值，
// 不与分布交叉核对（不对上游取整行为作假设）。
func (a *Adapter) ToStandard(req *domain.ParsedRequest, q domain.Question, ans adapter.Answer) (domain.StandardResult, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return domain.StandardResult{}, malformed("请求体中的问题定义无法解析")
	}
	d, err := defFor(defs, q)
	if err != nil {
		return domain.StandardResult{}, malformed("答案对应的问题不在请求中")
	}

	res := domain.StandardResult{
		SourceQuestionType: d.Type,
		Kind:               kindOf(d.Type),
		Metadata:           domain.ResultMetadata{SourceProtocol: Protocol, SourceQuestionID: d.ID},
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(ans.Raw, &head) != nil {
		return domain.StandardResult{}, malformed("答案不是 JSON 对象")
	}
	if head.Type != d.Type {
		return domain.StandardResult{}, malformed("答案类型与问题类型不一致")
	}

	switch d.Type {
	case typeNoul:
		var in struct {
			Noul *float64 `json:"noul"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Noul == nil {
			return domain.StandardResult{}, malformed("noul 缺失或类型错误")
		}
		if !inUnit(*in.Noul) {
			return domain.StandardResult{}, malformed("noul 概率不在 [0,1] 内")
		}
		res.Binary = &domain.BinaryResult{Probability: *in.Noul, SourceType: typeNoul}

	case typeChoice:
		var in struct {
			Choice        *string             `json:"choice"`
			Confidence    *float64            `json:"confidence"`
			Probabilities map[string]*float64 `json:"probabilities"`
		}
		if json.Unmarshal(ans.Raw, &in) != nil || in.Choice == nil {
			return domain.StandardResult{}, malformed("choice 缺失或类型错误")
		}
		if !contains(d.Choices, *in.Choice) {
			return domain.StandardResult{}, malformed("choice 不在请求的选项集合内")
		}
		probs, ok := presentProbs(in.Probabilities)
		if !ok || !sameKeys(probs, d.Choices) {
			return domain.StandardResult{}, malformed("probabilities 缺失，或其键与请求的选项集合不一致")
		}
		if _, err := domain.NormalizeMap(probs); err != nil {
			return domain.StandardResult{}, distErr(err)
		}
		if in.Confidence != nil && !inUnit(*in.Confidence) {
			return domain.StandardResult{}, malformed("confidence 不在 [0,1] 内")
		}
		choices := make([]domain.SourceChoice, 0, len(d.Choices))
		for _, c := range d.Choices {
			choices = append(choices, domain.SourceChoice{Value: c}) // 对象式协议无序，OriginalIndex 为 nil
		}
		res.Categorical = &domain.CategoricalResult{
			SelectedValue: *in.Choice, Probabilities: probs,
			Confidence: in.Confidence, SourceChoices: choices,
		}

	case typeScore:
		var in struct {
			Score         *float64            `json:"score"`
			Confidence    *float64            `json:"confidence"`
			Legend        map[string]string   `json:"legend"`
			Probabilities map[string]*float64 `json:"probabilities"`
		}
		n := len(d.Levels)
		if json.Unmarshal(ans.Raw, &in) != nil || in.Score == nil {
			return domain.StandardResult{}, malformed("score 缺失或类型错误")
		}
		if !(*in.Score >= 0 && *in.Score <= float64(n-1)) {
			return domain.StandardResult{}, malformed("score 不在 [0,%d] 内", n-1)
		}
		probs, ok := presentProbs(in.Probabilities)
		if !ok {
			return domain.StandardResult{}, malformed("probabilities 缺失或含空值")
		}
		ordered, err := domain.LevelProbabilities(probs, n)
		if err != nil {
			return domain.StandardResult{}, distErr(err)
		}
		if _, err := domain.Normalize(ordered); err != nil {
			return domain.StandardResult{}, distErr(err)
		}
		if in.Confidence != nil && !inUnit(*in.Confidence) {
			return domain.StandardResult{}, malformed("confidence 不在 [0,1] 内")
		}
		res.Ordinal = &domain.OrdinalResult{
			SelectedScore: *in.Score, Probabilities: probs, LevelLabels: legendOrCriteria(in.Legend, d.Levels),
			Confidence: in.Confidence, LevelCount: n, SourceScoreSemantics: domain.ScoreExpectedValue,
		}

	default:
		return domain.StandardResult{}, malformed("问题类型不支持映射")
	}
	return res, nil
}

// FromStandard 把标准层结果映射为问题 q 的 System One 答案（出映射），用于跨协议往返：
// 例如 Decisions 的答案经 ToStandard 后，渲染为 System One 的答案。它不是 adapter.ProtocolAdapter
// 的方法——不依赖插件状态，且不改变接口（接口的 Render 面向 StandardValue 安全值模板）。
//
// 规则：
//   - binary → noul：只输出概率，丢弃置信度（System One 的 noul 没有 confidence，ADR-0005 决策 1）；
//   - categorical → choice：选项集合、键序与类型以请求中的问题定义为准；结果的概率键必须恰等于
//     选项集合（布尔选中值按 domain.OptionKey 序列化为 "true"/"false"），概率原样输出；
//   - ordinal → score：score 一律由分布重算（归一化后的加权期望 domain.ExpectedScore），不使用
//     结果里记录的 SelectedScore；legend 取自请求的等级描述；LevelCount 必须等于请求的等级数；
//   - confidence 缺失时采用 DeLens 约定值 1（与 Render 一致，不代表模型置信度；置信度缺失的
//     处理策略仍属待确认，见研究文档 §6.3）；
//   - refusal 无法表示（System One 没有拒绝）。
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
	kind := kindOf(d.Type)
	switch {
	case res.Refusal != nil:
		return adapter.Answer{}, malformed("System One 没有拒绝表示，无法渲染 refusal")
	case kind == "":
		return adapter.Answer{}, malformed("问题类型不支持渲染")
	case res.Kind != kind:
		return adapter.Answer{}, malformed("标准类型 %q 与问题类型 %q 不符", res.Kind, d.Type)
	}

	var raw json.RawMessage
	switch d.Type {
	case typeNoul:
		b := res.Binary
		if b == nil {
			return adapter.Answer{}, malformed("缺少 binary 载荷")
		}
		if !inUnit(b.Probability) {
			return adapter.Answer{}, malformed("binary 概率不在 [0,1] 内")
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeNoul)},
			{"noul", marshal(b.Probability)},
		})

	case typeChoice:
		c := res.Categorical
		if c == nil {
			return adapter.Answer{}, malformed("缺少 categorical 载荷")
		}
		sel, err := domain.OptionKey(c.SelectedValue)
		if err != nil || !contains(d.Choices, sel) {
			return adapter.Answer{}, malformed("选中值不在请求的选项集合内")
		}
		if !sameKeys(c.Probabilities, d.Choices) {
			return adapter.Answer{}, malformed("概率键与请求的选项集合不一致")
		}
		if _, err := domain.NormalizeMap(c.Probabilities); err != nil {
			return adapter.Answer{}, distErr(err)
		}
		conf, err := confidenceOrDefault(c.Confidence)
		if err != nil {
			return adapter.Answer{}, err
		}
		probs := make([]kv, 0, len(d.Choices))
		for _, name := range d.Choices {
			probs = append(probs, kv{name, marshal(c.Probabilities[name])})
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeChoice)},
			{"choice", marshal(sel)},
			{"confidence", marshal(conf)},
			{"probabilities", encodeObject(probs)},
		})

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
		legend := make([]kv, 0, n)
		probs := make([]kv, 0, n)
		for i := 0; i < n; i++ {
			legend = append(legend, kv{strconv.Itoa(i), d.Levels[i]})
			probs = append(probs, kv{strconv.Itoa(i), marshal(ordered[i])})
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeScore)},
			{"score", marshal(domain.ExpectedScore(norm))},
			{"confidence", marshal(conf)},
			{"legend", encodeObject(legend)},
			{"probabilities", encodeObject(probs)},
		})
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

// legendOrCriteria 优先使用答案的 legend；legend 缺失或其键不恰为 0..n-1 时回退到请求中的等级描述
// （legend 只是描述性标签，不应让一个答案因它被判为异常而触发降级）。
func legendOrCriteria(legend map[string]string, levels []json.RawMessage) map[string]string {
	n := len(levels)
	valid := len(legend) == n
	for i := 0; valid && i < n; i++ {
		_, valid = legend[strconv.Itoa(i)]
	}
	if valid {
		return legend
	}
	labels := make(map[string]string, n)
	for i, raw := range levels {
		var s string
		_ = json.Unmarshal(raw, &s)
		labels[strconv.Itoa(i)] = s
	}
	return labels
}

// presentProbs 把允许空值的概率对象还原为 map；有 null 项（等同缺失）或整体缺失时 ok 为 false。
func presentProbs(m map[string]*float64) (out map[string]float64, ok bool) {
	if len(m) == 0 {
		return nil, false
	}
	out = make(map[string]float64, len(m))
	for k, v := range m {
		if v == nil {
			return nil, false
		}
		out[k] = *v
	}
	return out, true
}

func inUnit(f float64) bool { return f >= 0 && f <= 1 } // NaN 为假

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
