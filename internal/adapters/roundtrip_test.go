package adapters_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// 跨协议往返矩阵（TASK-12）：
//
//	System One 答案 → 标准层 → Decisions 答案 → 标准层 → System One 答案
//
// 输入全部来自两个插件内嵌的 verified fixture（doc-derived，非真实抓包，I-01 仍开放）。
// 本包是唯一允许同时 import 两个插件的位置（archtest 对非测试代码禁止）。
// 往返只断言"可保留的信息"（分布、标签、选项集、布尔类型）不变；有损点由单独的显式用例固定，
// 任何静默变化都会让这些用例失败（I-02、I-06）。

const traceID = "roundtrip-1"

func newS1() adapter.ProtocolAdapter  { return systemone.New(systemone.Deps{}) }
func newDec() adapter.ProtocolAdapter { return decisions.New(decisions.Deps{}) }

// fixtureBody 取插件内嵌的、已验证的 fixture 的 body。
func fixtureBody(t *testing.T, set fixture.Set, questionType string, kind fixture.Kind, id string) []byte {
	t.Helper()
	for _, f := range set.All() {
		if f.Status != fixture.StatusVerified || f.QuestionType != questionType || f.Kind != kind {
			continue
		}
		if id == "" || f.ID == id {
			return f.Body
		}
	}
	t.Fatalf("缺少已验证的 fixture：%s/%s/%s", questionType, kind, id)
	return nil
}

func s1Fixtures(t *testing.T) fixture.Set {
	t.Helper()
	set, err := systemone.Fixtures()
	require.NoError(t, err)
	return set
}

func decFixtures(t *testing.T) fixture.Set {
	t.Helper()
	set, err := decisions.Fixtures()
	require.NoError(t, err)
	return set
}

func parse(t *testing.T, a adapter.ProtocolAdapter, body []byte) *domain.ParsedRequest {
	t.Helper()
	req, err := a.Parse(body, traceID)
	require.NoError(t, err)
	require.False(t, req.Passthrough, "请求必须可解析：%s", req.PassthroughReason)
	return req
}

// callerAnswer 取上游响应中第 i 个调用方答案。
func callerAnswer(t *testing.T, a adapter.ProtocolAdapter, req *domain.ParsedRequest, resp []byte, i int) adapter.Answer {
	t.Helper()
	ua, err := a.ParseUpstream(req, resp)
	require.NoError(t, err)
	require.Greater(t, len(ua.Caller), i)
	return ua.Caller[i]
}

func toStd(t *testing.T, a adapter.ProtocolAdapter, req *domain.ParsedRequest, ans adapter.Answer) domain.StandardResult {
	t.Helper()
	res, err := a.ToStandard(req, req.Questions[ans.Index], ans)
	require.NoError(t, err)
	return res
}

func s1Response(answerID string, raw string) []byte {
	return []byte(`{"model":"m","answers":{"` + answerID + `":` + raw + `},"usage":{"input_tokens":1,"output_tokens":1}}`)
}

func decResponse(raw string) []byte {
	return []byte(`{"model":"m","answers":[` + raw + `],"usage":{"input_tokens":1,"output_tokens":0}}`)
}

func s1Request(id, question string) []byte {
	return []byte(`{"model":"m","state":"x","questions":{"` + id + `":` + question + `}}`)
}

func decRequest(question string) []byte {
	return []byte(`{"model":"gpt-6-luna","input":"x","questions":[` + question + `]}`)
}

func numberField(t *testing.T, raw json.RawMessage, key string) float64 {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	v, ok := m[key].(float64)
	require.True(t, ok, "字段 %s 不是数字：%s", key, raw)
	return v
}

// ---------------------------------------------------------------------------
// 往返矩阵：System One fixture → 标准层 → Decisions → 标准层 → System One
// ---------------------------------------------------------------------------

type s1Case struct {
	questionType string
	// decQuestion 是与 fixture 中的 System One 问题语义对应的 Decisions 问题。刻意让选项顺序
	// 与 System One 的书写顺序不同，验证数组顺序以 Decisions 请求为准。
	decQuestion string
}

var s1Cases = []s1Case{
	{"noul", `{"type":"predicate","name":"billing","instructions":"是否与账单有关"}`},
	{"choice", `{"type":"choice","name":"tone","instructions":"语气","choices":[{"value":"excited"},{"value":"calm"},{"value":"angry"}]}`},
	{"score", `{"type":"score","name":"urgency","instructions":"紧急程度","levels":[{"label":"Can wait"},{"label":"Needs attention this week"},{"label":"Needs attention today"}]}`},
}

func TestRoundTrip_SystemOne经Decisions回到SystemOne(t *testing.T) {
	s1, dec := newS1(), newDec()
	set := s1Fixtures(t)

	for _, tc := range s1Cases {
		t.Run(tc.questionType, func(t *testing.T) {
			s1Req := parse(t, s1, fixtureBody(t, set, tc.questionType, fixture.KindRequest, ""))
			s1Ans := callerAnswer(t, s1, s1Req, fixtureBody(t, set, tc.questionType, fixture.KindResponse, ""), 0)
			decReq := parse(t, dec, decRequest(tc.decQuestion))

			// System One → 标准层
			std1 := toStd(t, s1, s1Req, s1Ans)
			// 标准层 → Decisions
			decAns, err := decisions.FromStandard(decReq, decReq.Questions[0], std1)
			require.NoError(t, err)
			// Decisions → 标准层
			std2 := toStd(t, dec, decReq, decAns)
			// 标准层 → System One
			back, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std2)
			require.NoError(t, err)

			// 终点与起点语义相等：分布、标签、选项集、置信度都没有变化。
			assert.JSONEq(t, string(s1Ans.Raw), string(back.Raw))
			assert.Equal(t, s1Ans.QuestionID, back.QuestionID)

			// 两次入映射得到的标准层，在可保留的信息上相等。
			assert.Equal(t, std1.Kind, std2.Kind)
			switch std1.Kind {
			case domain.KindBinary:
				assert.Equal(t, std1.Binary.Probability, std2.Binary.Probability)
				assert.Nil(t, std2.Binary.Confidence)
			case domain.KindCategorical:
				assert.Equal(t, std1.Categorical.Probabilities, std2.Categorical.Probabilities)
				assert.Equal(t, std1.Categorical.SelectedValue, std2.Categorical.SelectedValue)
				assert.Equal(t, std1.Categorical.Confidence, std2.Categorical.Confidence)
			case domain.KindOrdinal:
				assert.Equal(t, std1.Ordinal.Probabilities, std2.Ordinal.Probabilities)
				assert.Equal(t, std1.Ordinal.LevelLabels, std2.Ordinal.LevelLabels)
				assert.Equal(t, std1.Ordinal.LevelCount, std2.Ordinal.LevelCount)
				assert.Equal(t, std1.Ordinal.Confidence, std2.Ordinal.Confidence)
				assert.InDelta(t, std1.Ordinal.SelectedScore, std2.Ordinal.SelectedScore, 1e-9)
				assert.Equal(t, domain.ScoreExpectedValue, std2.Ordinal.SourceScoreSemantics)
			}
		})
	}
}

func TestRoundTrip_SystemOne的choice在Decisions中按Decisions请求顺序输出并记录顺序(t *testing.T) {
	s1, dec := newS1(), newDec()
	set := s1Fixtures(t)
	s1Req := parse(t, s1, fixtureBody(t, set, "choice", fixture.KindRequest, ""))
	s1Ans := callerAnswer(t, s1, s1Req, fixtureBody(t, set, "choice", fixture.KindResponse, ""), 0)
	decReq := parse(t, dec, decRequest(s1Cases[1].decQuestion))

	std1 := toStd(t, s1, s1Req, s1Ans)
	// System One 的选项无序：sourceChoices 没有 originalIndex，书写顺序为 angry、calm、excited。
	assert.Equal(t, []domain.SourceChoice{{Value: "angry"}, {Value: "calm"}, {Value: "excited"}}, std1.Categorical.SourceChoices)

	decAns, err := decisions.FromStandard(decReq, decReq.Questions[0], std1)
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"choice","name":"tone","choice":"calm","confidence":0.7,"probabilities":[`+
		`{"value":"excited","probability":0.05},{"value":"calm","probability":0.8},{"value":"angry","probability":0.15}]}`, string(decAns.Raw))

	// 数组式协议的入映射记录请求中的顺序（excited、calm、angry）。
	std2 := toStd(t, dec, decReq, decAns)
	zero, one, two := 0, 1, 2
	assert.Equal(t, []domain.SourceChoice{
		{Value: "excited", OriginalIndex: &zero}, {Value: "calm", OriginalIndex: &one}, {Value: "angry", OriginalIndex: &two},
	}, std2.Categorical.SourceChoices)
}

// ---------------------------------------------------------------------------
// 反向矩阵：Decisions fixture → 标准层 → System One → 标准层 → Decisions
// ---------------------------------------------------------------------------

type decCase struct {
	name         string
	questionType string
	reqID        string // Decisions 请求 fixture 的 id；空表示按类型取第一个
	respID       string
	s1ID         string
	s1Question   string
}

var decCases = []decCase{
	{"predicate", "predicate", "decisions.predicate.request", "decisions.predicate.response",
		"damaged", `{"type":"noul","instructions":"是否损坏"}`},
	{"choice 字符串", "choice", "decisions.choice.request", "decisions.choice.response",
		"department", `{"type":"choice","instructions":"部门","criteria":{"billing":"账单","technical":"技术","shipping":"物流","other":"其他"}}`},
	{"choice 布尔", "choice", "decisions.choice.request-bool", "decisions.choice.response-bool",
		"confirmed", `{"type":"choice","instructions":"是否确认","criteria":{"true":"是","false":"否"}}`},
	{"score", "score", "decisions.score.request", "decisions.score.response",
		"severity", `{"type":"score","instructions":"严重程度","criteria":["Cosmetic","Workaround available","Fully blocked"]}`},
}

func TestRoundTrip_Decisions经SystemOne回到Decisions(t *testing.T) {
	s1, dec := newS1(), newDec()
	set := decFixtures(t)

	for _, tc := range decCases {
		t.Run(tc.name, func(t *testing.T) {
			decReq := parse(t, dec, fixtureBody(t, set, tc.questionType, fixture.KindRequest, tc.reqID))
			decAns := callerAnswer(t, dec, decReq, fixtureBody(t, set, tc.questionType, fixture.KindResponse, tc.respID), 0)
			s1Req := parse(t, s1, s1Request(tc.s1ID, tc.s1Question))

			std1 := toStd(t, dec, decReq, decAns)
			s1Out, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std1)
			require.NoError(t, err)
			std2 := toStd(t, s1, s1Req, s1Out)
			back, err := decisions.FromStandard(decReq, decReq.Questions[0], std2)
			require.NoError(t, err)

			assert.JSONEq(t, string(decAns.Raw), string(back.Raw), "终点与起点语义相等（含 name、标签、布尔类型）")
		})
	}
}

func TestRoundTrip_布尔选项的类型在往返中保留(t *testing.T) {
	s1, dec := newS1(), newDec()
	set := decFixtures(t)
	c := decCases[2]
	decReq := parse(t, dec, fixtureBody(t, set, c.questionType, fixture.KindRequest, c.reqID))
	decAns := callerAnswer(t, dec, decReq, fixtureBody(t, set, c.questionType, fixture.KindResponse, c.respID), 0)
	s1Req := parse(t, s1, s1Request(c.s1ID, c.s1Question))

	std1 := toStd(t, dec, decReq, decAns)
	assert.Equal(t, true, std1.Categorical.SelectedValue, "Decisions 的选中值是布尔 true")
	assert.Equal(t, map[string]float64{"true": 0.9, "false": 0.1}, std1.Categorical.Probabilities, "概率键是序列化后的字符串")
	zero, one := 0, 1
	assert.Equal(t, []domain.SourceChoice{{Value: true, OriginalIndex: &zero}, {Value: false, OriginalIndex: &one}}, std1.Categorical.SourceChoices)

	s1Out, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std1)
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"choice","choice":"true","confidence":0.88,"probabilities":{"true":0.9,"false":0.1}}`, string(s1Out.Raw),
		"System One 只有字符串选项，布尔 true 序列化为 \"true\"")

	std2 := toStd(t, s1, s1Req, s1Out)
	assert.Equal(t, "true", std2.Categorical.SelectedValue, "经 System One 后选中值变为字符串（有损但可逆）")

	back, err := decisions.FromStandard(decReq, decReq.Questions[0], std2)
	require.NoError(t, err)
	var out struct {
		Choice any `json:"choice"`
	}
	require.NoError(t, json.Unmarshal(back.Raw, &out))
	assert.Equal(t, true, out.Choice, "回到 Decisions 时按请求中的选项定义恢复为布尔")
}

// ---------------------------------------------------------------------------
// 有损点：显式固定，避免静默变化（I-02、I-06）
// ---------------------------------------------------------------------------

// 二元题的置信度在出映射时被丢弃：noul 与 predicate 都没有 confidence 字段（ADR-0005 决策 1；
// I-02 已按官方文档核实 predicate 无 confidence）。
func TestLossy_二元题置信度被丢弃(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("b", `{"type":"noul"}`))
	decReq := parse(t, dec, decRequest(`{"type":"predicate","name":"b","instructions":"x"}`))
	withConf := domain.StandardResult{
		SourceQuestionType: "hypothetical", Kind: domain.KindBinary,
		Binary: &domain.BinaryResult{Probability: 0.75, Confidence: ptr(0.85), SourceType: "hypothetical"},
	}

	s1Out, err := systemone.FromStandard(s1Req, s1Req.Questions[0], withConf)
	require.NoError(t, err)
	assert.Equal(t, `{"type":"noul","noul":0.75}`, string(s1Out.Raw))
	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], withConf)
	require.NoError(t, err)
	assert.Equal(t, `{"type":"predicate","name":"b","probability":0.75}`, string(decOut.Raw))

	assert.Nil(t, toStd(t, s1, s1Req, s1Out).Binary.Confidence, "往返后置信度已无法找回")
	assert.Nil(t, toStd(t, dec, decReq, decOut).Binary.Confidence)
}

// score 字段是分布的加权期望，不是选中等级：两个协议都不给出"最可能的等级"。选中等级只能从分布
// 导出（并列取较高，OD-11）。当期望值与最高概率等级不同时，只读 score 字段的使用方会得到与
// Argmax 不同的等级——如何取整是业务问题（I-06），在业务验证之前，这里把现状固定下来。
func TestLossy_期望值与最高概率等级可以不同(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("u", `{"type":"score","criteria":["低","中","高"]}`))
	decReq := parse(t, dec, decRequest(`{"type":"score","name":"u","instructions":"x","levels":[{"label":"低"},{"label":"中"},{"label":"高"}]}`))
	// 分布 {0.4, 0, 0.6}：加权期望 1.2，最高概率等级 2。
	s1Ans := adapter.Answer{Index: 0, QuestionID: "u", Raw: json.RawMessage(
		`{"type":"score","score":1.2,"confidence":0.5,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.4,"1":0,"2":0.6}}`)}

	std := toStd(t, s1, s1Req, s1Ans)
	probs, err := domain.LevelProbabilities(std.Ordinal.Probabilities, 3)
	require.NoError(t, err)
	assert.Equal(t, 2, domain.Argmax(probs), "选中等级由分布导出")
	assert.InDelta(t, 1.2, std.Ordinal.SelectedScore, 1e-12)

	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], std)
	require.NoError(t, err)
	s1Out, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std)
	require.NoError(t, err)
	for _, raw := range []json.RawMessage{decOut.Raw, s1Out.Raw} {
		score := numberField(t, raw, "score")
		assert.InDelta(t, 1.2, score, 1e-12, "两个协议输出的都是加权期望，而不是选中等级 2")
		assert.NotEqual(t, 2, int(math.Round(score)), "四舍五入的期望值（1）与最高概率等级（2）不同")
	}
	// 分布本身经往返保持不变，所以基于分布的触发判断（risk 的 Argmax）不受影响。
	std2 := toStd(t, dec, decReq, decOut)
	assert.Equal(t, std.Ordinal.Probabilities, std2.Ordinal.Probabilities)
}

// 出映射不使用标准层里记录的 SelectedScore：与分布不一致的上游原值会在往返后被分布重算的期望替换。
// 入映射不核对二者（不对上游的取整行为作假设）。
func TestLossy_上游报告的score与分布不一致时往返后以分布为准(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("u", `{"type":"score","criteria":["低","中","高"]}`))
	decReq := parse(t, dec, decRequest(`{"type":"score","name":"u","instructions":"x","levels":[{"label":"低"},{"label":"中"},{"label":"高"}]}`))
	s1Ans := adapter.Answer{Index: 0, QuestionID: "u", Raw: json.RawMessage(
		`{"type":"score","score":0.5,"confidence":0.5,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}`)}

	std := toStd(t, s1, s1Req, s1Ans)
	assert.Equal(t, 0.5, std.Ordinal.SelectedScore, "入映射保留上游原值")

	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], std)
	require.NoError(t, err)
	assert.InDelta(t, 1.7, numberField(t, decOut.Raw, "score"), 1e-12, "出映射由分布重算：1×0.1 + 2×0.8")
	back, err := systemone.FromStandard(s1Req, s1Req.Questions[0], toStd(t, dec, decReq, decOut))
	require.NoError(t, err)
	assert.InDelta(t, 1.7, numberField(t, back.Raw, "score"), 1e-12)
}

// 置信度缺失时出映射采用 DeLens 约定值 1：这不是上游给出的信号。缺失时的处理策略仍待确认
// （研究文档 §6.3），这里固定当前行为。
func TestLossy_置信度缺失被约定值填充(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("t", `{"type":"choice","criteria":{"a":"A","b":"B"}}`))
	decReq := parse(t, dec, decRequest(`{"type":"choice","name":"t","instructions":"x","choices":[{"value":"a"},{"value":"b"}]}`))
	s1Ans := adapter.Answer{Index: 0, QuestionID: "t", Raw: json.RawMessage(
		`{"type":"choice","choice":"a","probabilities":{"a":0.6,"b":0.4}}`)} // 没有 confidence

	std := toStd(t, s1, s1Req, s1Ans)
	assert.Nil(t, std.Categorical.Confidence)

	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], std)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, numberField(t, decOut.Raw, "confidence"), 0)
	back, err := systemone.FromStandard(s1Req, s1Req.Questions[0], toStd(t, dec, decReq, decOut))
	require.NoError(t, err)
	assert.InDelta(t, 1.0, numberField(t, back.Raw, "confidence"), 0, "往返后出现了上游从未给出的 confidence")
}

// 等级标签以目标请求为准：Decisions 请求中的标签与 System One 的描述不同，回到 System One 时
// legend 是 System One 请求里的描述，Decisions 的标签不会泄漏过去。
func TestLossy_等级标签以目标请求的定义为准(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("u", `{"type":"score","criteria":["低","中","高"]}`))
	decReq := parse(t, dec, decRequest(`{"type":"score","name":"u","instructions":"x","levels":[{"label":"Low"},{"label":"Mid"},{"label":"High"}]}`))
	s1Ans := adapter.Answer{Index: 0, QuestionID: "u", Raw: json.RawMessage(
		`{"type":"score","score":1,"confidence":0.5,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.2,"1":0.6,"2":0.2}}`)}

	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], toStd(t, s1, s1Req, s1Ans))
	require.NoError(t, err)
	assert.Contains(t, string(decOut.Raw), `"label":"Mid"`)
	assert.NotContains(t, string(decOut.Raw), "中")

	std2 := toStd(t, dec, decReq, decOut)
	assert.Equal(t, map[string]string{"0": "Low", "1": "Mid", "2": "High"}, std2.Ordinal.LevelLabels)
	back, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std2)
	require.NoError(t, err)
	assert.JSONEq(t, string(s1Ans.Raw), string(back.Raw), "legend 回到 System One 请求中的描述")
}

// 容差内的分布不被改写：概率和为 1.0004 的答案经往返逐值不变（不会被静默归一化）。
func TestLossy_容差内的概率不被归一化(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("t", `{"type":"choice","criteria":{"a":"A","b":"B"}}`))
	decReq := parse(t, dec, decRequest(`{"type":"choice","name":"t","instructions":"x","choices":[{"value":"a"},{"value":"b"}]}`))
	raw := `{"type":"choice","choice":"a","confidence":0.5,"probabilities":{"a":0.6004,"b":0.4}}`
	s1Ans := adapter.Answer{Index: 0, QuestionID: "t", Raw: json.RawMessage(raw)}

	decOut, err := decisions.FromStandard(decReq, decReq.Questions[0], toStd(t, s1, s1Req, s1Ans))
	require.NoError(t, err)
	back, err := systemone.FromStandard(s1Req, s1Req.Questions[0], toStd(t, dec, decReq, decOut))
	require.NoError(t, err)
	assert.JSONEq(t, raw, string(back.Raw))
}

// Decisions 的 refusal 没有 System One 对应物：无法映射回 System One，由调用方按该分类的
// 降级策略处理（ADR-0007 第 4 条）；回到 Decisions 则可以。
func TestLossy_refusal无法映射到SystemOne(t *testing.T) {
	s1, dec := newS1(), newDec()
	set := decFixtures(t)
	decReq := parse(t, dec, fixtureBody(t, set, "predicate", fixture.KindRequest, "decisions.predicate.request"))
	decAns := callerAnswer(t, dec, decReq, fixtureBody(t, set, "predicate", fixture.KindResponse, "decisions.predicate.response-refusal"), 0)
	s1Req := parse(t, s1, s1Request("damaged", `{"type":"noul"}`))

	std := toStd(t, dec, decReq, decAns)
	require.NotNil(t, std.Refusal)
	_, err := systemone.FromStandard(s1Req, s1Req.Questions[0], std)
	assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)

	back, err := decisions.FromStandard(decReq, decReq.Questions[0], std)
	require.NoError(t, err)
	assert.JSONEq(t, string(decAns.Raw), string(back.Raw))
}

// ---------------------------------------------------------------------------
// 目标问题与结果不匹配：返回 ErrMalformedAnswer
// ---------------------------------------------------------------------------

func TestMismatch_等级数与选项集合不一致(t *testing.T) {
	s1, dec := newS1(), newDec()
	s1Req := parse(t, s1, s1Request("u", `{"type":"score","criteria":["低","中","高"]}`))
	s1Ans := adapter.Answer{Index: 0, QuestionID: "u", Raw: json.RawMessage(
		`{"type":"score","score":1,"confidence":0.5,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.2,"1":0.6,"2":0.2}}`)}
	scoreStd := toStd(t, s1, s1Req, s1Ans)

	// 目标 Decisions 题有 4 个等级：不做等级缩放（ADR-0005 决策 3），直接拒绝。
	dec4 := parse(t, dec, decRequest(`{"type":"score","name":"u","instructions":"x","levels":[{"label":"a"},{"label":"b"},{"label":"c"},{"label":"d"}]}`))
	_, err := decisions.FromStandard(dec4, dec4.Questions[0], scoreStd)
	assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)

	// 目标 Decisions 题只有 2 个选项，而结果有 3 个。
	s1Choice := parse(t, s1, s1Request("t", `{"type":"choice","criteria":{"a":"A","b":"B","c":"C"}}`))
	choiceAns := adapter.Answer{Index: 0, QuestionID: "t", Raw: json.RawMessage(
		`{"type":"choice","choice":"a","confidence":0.5,"probabilities":{"a":0.5,"b":0.3,"c":0.2}}`)}
	choiceStd := toStd(t, s1, s1Choice, choiceAns)
	dec2 := parse(t, dec, decRequest(`{"type":"choice","name":"t","instructions":"x","choices":[{"value":"a"},{"value":"b"}]}`))
	_, err = decisions.FromStandard(dec2, dec2.Questions[0], choiceStd)
	assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)

	// 反方向：System One 目标题的选项多于结果。
	s1Wide := parse(t, s1, s1Request("t", `{"type":"choice","criteria":{"a":"A","b":"B","c":"C","d":"D"}}`))
	_, err = systemone.FromStandard(s1Wide, s1Wide.Questions[0], choiceStd)
	assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
}

func ptr(v float64) *float64 { return &v }
