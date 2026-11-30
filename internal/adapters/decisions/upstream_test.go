package decisions_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// 对应 mixedBody 的 5 个调用方答案与 3 个注入答案（字面量，独立于 Render）。
const (
	a0 = `{"type":"predicate","name":"p","probability":0.9}`
	a1 = `{"type":"choice","name":"c","choice":"a","confidence":0.8,"probabilities":[{"value":"a","probability":0.7},{"value":"b","probability":0.3}]}`
	a2 = `{"type":"refusal","name":"s"}`
	a3 = `{"type":"predicate","name":null,"probability":0.1}`
	a4 = `{"type":"choice","name":"yn","choice":true,"confidence":0.5,"probabilities":[{"value":true,"probability":0.6},{"value":false,"probability":0.4}]}`
	i0 = `{"type":"predicate","name":"__delens_risk","probability":0.2}`
	i1 = `{"type":"choice","name":"__delens_cat","choice":"a","confidence":0.5,"probabilities":[{"value":"a","probability":0.5},{"value":true,"probability":0.5}]}`
	i2 = `{"type":"score","name":"__delens_ord","score":0.7,"confidence":0.4,"probabilities":[{"value":0,"label":"低","probability":0.3},{"value":1,"label":"高","probability":0.7}]}`

	usageFull = `{"input_tokens":100,"input_tokens_details":{"cached_tokens":64,"cache_write_tokens":0},"output_tokens":7,"output_tokens_details":{"reasoning_tokens":3},"total_tokens":107}`
)

func response(usage string, answers ...string) []byte {
	out := `{"model":"gpt-6-luna","answers":[`
	for i, a := range answers {
		if i > 0 {
			out += ","
		}
		out += a
	}
	return []byte(out + `],"usage":` + usage + `}`)
}

func injected(t *testing.T) *domain.ParsedRequest {
	t.Helper()
	inj, err := newAdapter().Inject(mustParse(t, mixedBody), injectSpecs)
	require.NoError(t, err)
	return inj
}

func TestParseUpstream_SeparatesCallerAndInjected(t *testing.T) {
	inj := injected(t)
	ua, err := newAdapter().ParseUpstream(inj, response(usageFull, a0, a1, a2, a3, a4, i0, i1, i2))
	require.NoError(t, err)

	require.Len(t, ua.Caller, 5)
	wantCaller := []struct {
		id  string
		raw string
	}{{"p", a0}, {"c", a1}, {"s", a2}, {"", a3}, {"yn", a4}}
	for i, w := range wantCaller {
		assert.Equal(t, i, ua.Caller[i].Index)
		assert.Equal(t, w.id, ua.Caller[i].QuestionID)
		assert.JSONEq(t, w.raw, string(ua.Caller[i].Raw))
	}
	require.Len(t, ua.Injected, 3)
	assert.JSONEq(t, i0, string(ua.Injected["__delens_risk"].Raw))
	assert.Equal(t, 5, ua.Injected["__delens_risk"].Index)
	assert.JSONEq(t, i2, string(ua.Injected["__delens_ord"].Raw))
}

func TestParseUpstream_Anomalies(t *testing.T) {
	a := newAdapter()
	inj := injected(t)
	orig := mustParse(t, mixedBody)

	t.Run("注入题答案缺失不是错误", func(t *testing.T) {
		ua, err := a.ParseUpstream(inj, response(usageFull, a0, a1, a2, a3, a4, i0))
		require.NoError(t, err)
		assert.Len(t, ua.Caller, 5)
		assert.Len(t, ua.Injected, 1)
	})
	t.Run("注入题名称不符视为缺失", func(t *testing.T) {
		wrong := `{"type":"predicate","name":"__delens_other","probability":0.2}`
		ua, err := a.ParseUpstream(inj, response(usageFull, a0, a1, a2, a3, a4, wrong, i1, i2))
		require.NoError(t, err)
		assert.NotContains(t, ua.Injected, "__delens_risk")
		assert.Len(t, ua.Injected, 2)
	})
	t.Run("注入题 refusal 被保留", func(t *testing.T) {
		ref := `{"type":"refusal","name":"__delens_risk"}`
		ua, err := a.ParseUpstream(inj, response(usageFull, a0, a1, a2, a3, a4, ref, i1, i2))
		require.NoError(t, err)
		assert.JSONEq(t, ref, string(ua.Injected["__delens_risk"].Raw))
	})

	bad := []struct {
		name string
		req  *domain.ParsedRequest
		body []byte
	}{
		{"调用方答案缺失", inj, response(usageFull, a0, a1, a2, a3)},
		{"答案多于问题（响应未剥离）", orig, response(usageFull, a0, a1, a2, a3, a4, i0)},
		{"调用方答案名称不符", inj, response(usageFull, a1, a0, a2, a3, a4, i0, i1, i2)},
		{"调用方答案类型不符", inj, response(usageFull, a0, a0, a2, a3, a4, i0, i1, i2)},
		{"未命名问题的答案带名称", inj, response(usageFull, a0, a1, a2, `{"type":"predicate","name":"x","probability":0.1}`, a4, i0, i1, i2)},
		{"缺少 answers", inj, []byte(`{"model":"m"}`)},
		{"不是 JSON", inj, []byte(`oops`)},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.ParseUpstream(tc.req, tc.body)
			assert.Error(t, err)
		})
	}
}

func TestAssemble_StripsInjectedAndKeepsEnvelope(t *testing.T) {
	a := newAdapter()
	inj := injected(t)
	upstream := response(usageFull, a0, a1, a2, a3, a4, i0, i1, i2)

	out, err := a.Assemble(inj, upstream, nil)
	require.NoError(t, err)
	// 调用方答案数量、顺序不变；调用方的 refusal 与 null name 原样保留；usage 细项原样透传。
	assert.JSONEq(t, string(response(usageFull, a0, a1, a2, a3, a4)), string(out))
	assert.NotContains(t, string(out), "__delens_")
}

func TestAssemble_Overrides(t *testing.T) {
	a := newAdapter()
	inj := injected(t)
	upstream := response(usageFull, a0, a1, a2, a3, a4, i0, i1, i2)

	repl := adapter.Answer{Index: 2, QuestionID: "s", Raw: json.RawMessage(`{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[]}`)}
	out, err := a.Assemble(inj, upstream, map[int]adapter.Answer{2: repl})
	require.NoError(t, err)
	assert.JSONEq(t, string(response(usageFull, a0, a1, string(repl.Raw), a3, a4)), string(out), "只有目标题被覆盖")

	for _, idx := range []int{5, 7, 8, -1} {
		_, err := a.Assemble(inj, upstream, map[int]adapter.Answer{idx: repl})
		assert.Error(t, err, "覆盖注入题或不存在的下标 %d 必须被拒绝", idx)
	}
	_, err = a.Assemble(inj, upstream, map[int]adapter.Answer{0: {Index: 0, Raw: json.RawMessage(`not json`)}})
	assert.Error(t, err, "覆盖答案必须是合法 JSON")
}

func TestAssemble_PassesThroughUnknownEnvelopeFields(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, body(`"x"`, `[`+qPredicate+`]`))
	out, err := a.Assemble(req, []byte(`{"model":"m","answers":[`+a0+`],"usage":{"input_tokens":1,"future_field":{"x":1}},"extra":true}`), nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"m","answers":[`+a0+`],"usage":{"input_tokens":1,"future_field":{"x":1}},"extra":true}`, string(out))
}

func TestToStandard(t *testing.T) {
	a := newAdapter()
	inj := injected(t)
	ua, err := a.ParseUpstream(inj, response(usageFull, a0, a1, a2, a3, a4, i0, i1, i2))
	require.NoError(t, err)
	q := func(i int) domain.Question { return inj.Questions[i] }

	t.Run("predicate：confidence 为空（I-02 已按官方 schema 核实）", func(t *testing.T) {
		res, err := a.ToStandard(inj, q(5), ua.Injected["__delens_risk"])
		require.NoError(t, err)
		assert.Equal(t, domain.KindBinary, res.Kind)
		assert.Equal(t, "predicate", res.SourceQuestionType)
		assert.Equal(t, &domain.BinaryResult{Probability: 0.2, SourceType: "predicate"}, res.Binary)
		assert.Equal(t, domain.ResultMetadata{SourceProtocol: domain.ProtocolDecisions, SourceQuestionID: "__delens_risk"}, res.Metadata)
	})
	t.Run("choice：保留原始值类型与顺序", func(t *testing.T) {
		res, err := a.ToStandard(inj, q(6), ua.Injected["__delens_cat"])
		require.NoError(t, err)
		require.NotNil(t, res.Categorical)
		assert.Equal(t, "a", res.Categorical.SelectedValue)
		assert.Equal(t, map[string]float64{"a": 0.5, "true": 0.5}, res.Categorical.Probabilities)
		require.NotNil(t, res.Categorical.Confidence)
		assert.Equal(t, 0.5, *res.Categorical.Confidence)
		zero, one := 0, 1
		assert.Equal(t, []domain.SourceChoice{
			{Value: "a", OriginalIndex: &zero}, {Value: true, OriginalIndex: &one},
		}, res.Categorical.SourceChoices)
	})
	t.Run("score：源值为概率加权期望", func(t *testing.T) {
		res, err := a.ToStandard(inj, q(7), ua.Injected["__delens_ord"])
		require.NoError(t, err)
		require.NotNil(t, res.Ordinal)
		assert.Equal(t, 0.7, res.Ordinal.SelectedScore)
		assert.Equal(t, 2, res.Ordinal.LevelCount)
		assert.Equal(t, domain.ScoreExpectedValue, res.Ordinal.SourceScoreSemantics)
		assert.Equal(t, map[string]float64{"0": 0.3, "1": 0.7}, res.Ordinal.Probabilities)
		assert.Equal(t, map[string]string{"0": "低", "1": "高"}, res.Ordinal.LevelLabels)
	})
	t.Run("refusal", func(t *testing.T) {
		res, err := a.ToStandard(inj, q(2), ua.Caller[2])
		require.NoError(t, err)
		assert.NotNil(t, res.Refusal)
		assert.Nil(t, res.Binary)
	})

	malformed := []struct {
		name  string
		index int
		raw   string
	}{
		{"概率超出 [0,1]", 5, `{"type":"predicate","name":"__delens_risk","probability":1.2}`},
		{"缺 probability", 5, `{"type":"predicate","name":"__delens_risk"}`},
		{"类型与问题不符", 5, i1},
		{"choice 选中值不在选项内", 6, `{"type":"choice","name":"__delens_cat","choice":"z","confidence":0.5,"probabilities":[{"value":"a","probability":0.5},{"value":true,"probability":0.5}]}`},
		{"字符串 \"true\" 不是布尔 true", 6, `{"type":"choice","name":"__delens_cat","choice":"a","confidence":0.5,"probabilities":[{"value":"a","probability":0.5},{"value":"true","probability":0.5}]}`},
		{"choice 概率缺选项", 6, `{"type":"choice","name":"__delens_cat","choice":"a","confidence":0.5,"probabilities":[{"value":"a","probability":1}]}`},
		{"choice 缺 confidence", 6, `{"type":"choice","name":"__delens_cat","choice":"a","probabilities":[{"value":"a","probability":0.5},{"value":true,"probability":0.5}]}`},
		{"score 超出等级范围", 7, `{"type":"score","name":"__delens_ord","score":1.5,"confidence":0.4,"probabilities":[{"value":0,"label":"低","probability":0.3},{"value":1,"label":"高","probability":0.7}]}`},
		{"score 概率缺等级", 7, `{"type":"score","name":"__delens_ord","score":0.5,"confidence":0.4,"probabilities":[{"value":0,"label":"低","probability":1}]}`},
		{"score 等级索引非法", 7, `{"type":"score","name":"__delens_ord","score":0.5,"confidence":0.4,"probabilities":[{"value":0,"label":"低","probability":0.5},{"value":5,"label":"高","probability":0.5}]}`},
		{"答案不是 JSON 对象", 5, `[1]`},
	}
	for _, tc := range malformed {
		t.Run("异常："+tc.name, func(t *testing.T) {
			_, err := a.ToStandard(inj, q(tc.index), adapter.Answer{Index: tc.index, QuestionID: q(tc.index).ID, Raw: json.RawMessage(tc.raw)})
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}

// 已声明的安全值（按题序）：p=0、c="a"、s=等级 0、无名 predicate=0、yn=false。
type mixedSafeValues struct{ skip int }

func (m mixedSafeValues) SafeValue(_ domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	if q.Index == m.skip {
		return domain.StandardValue{}, false
	}
	switch q.Index {
	case 1:
		return domain.StandardValue{Kind: domain.KindCategorical, Selected: "a"}, true
	case 4:
		return domain.StandardValue{Kind: domain.KindCategorical, Selected: false}, true
	case 2:
		return domain.StandardValue{Kind: domain.KindOrdinal, Level: 0}, true
	}
	return domain.StandardValue{Kind: domain.KindBinary}, true
}

func TestSafeResponse(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	safe := mixedSafeValues{skip: -1}
	require.Equal(t, adapter.Bypass{OK: true, QuestionIndex: -1}, a.CanBypass(req, safe, fixture.LevelDocDerived))

	out, err := a.SafeResponse(req, safe, fixture.LevelDocDerived)
	require.NoError(t, err)
	zeroUsage := `{"input_tokens":0,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":0,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":0}`
	want := response(zeroUsage,
		`{"type":"predicate","name":"p","probability":0}`,
		`{"type":"choice","name":"c","choice":"a","confidence":1,"probabilities":[{"value":"a","probability":1},{"value":"b","probability":0}]}`,
		`{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":1},{"value":1,"label":"中","probability":0},{"value":2,"label":"高","probability":0}]}`,
		`{"type":"predicate","name":null,"probability":0}`,
		`{"type":"choice","name":"yn","choice":false,"confidence":1,"probabilities":[{"value":true,"probability":0},{"value":false,"probability":1}]}`,
	)
	// 请求的 model 是 "m"，安全响应回显它。
	var wantDoc map[string]any
	require.NoError(t, json.Unmarshal(want, &wantDoc))
	wantDoc["model"] = "m"
	wantJSON, _ := json.Marshal(wantDoc)
	assert.JSONEq(t, string(wantJSON), string(out))
}

func TestCanBypass_Reasons(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	tests := []struct {
		name   string
		req    *domain.ParsedRequest
		safe   adapter.SafeValues
		min    fixture.Level
		reason domain.RouteReason
		index  int
	}{
		{"缺少安全值", req, mixedSafeValues{skip: 3}, fixture.LevelDocDerived, domain.ReasonSafeValueUndeclared, 3},
		{"安全值与问题不符", req, badSafe{}, fixture.LevelDocDerived, domain.ReasonSafeValueUndeclared, 1},
		{"fixture 等级不足", req, mixedSafeValues{skip: -1}, fixture.LevelCaptured, domain.ReasonUnknownQuestionType, 0},
		{"未知问题类型", mustParse(t, body(`"x"`, `[{"type":"exotic","instructions":"x"}]`)), mixedSafeValues{skip: -1}, fixture.LevelDocDerived, domain.ReasonUnknownQuestionType, -1},
		{"透传请求", mustParse(t, body(`"x"`, `[`+qPredicate+`]`, `"stream":true`)), mixedSafeValues{skip: -1}, fixture.LevelDocDerived, domain.ReasonUnsupportedFeature, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := a.CanBypass(tc.req, tc.safe, tc.min)
			assert.False(t, res.OK)
			assert.Equal(t, tc.reason, res.Reason)
			assert.Equal(t, tc.index, res.QuestionIndex)
			_, err := a.SafeResponse(tc.req, tc.safe, tc.min)
			assert.ErrorIs(t, err, adapter.ErrCannotBypass)
		})
	}
}

// badSafe 为第 2 个问题声明了不在选项内的安全值。
type badSafe struct{}

func (badSafe) SafeValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	if q.Index == 1 {
		return domain.StandardValue{Kind: domain.KindCategorical, Selected: "z"}, true
	}
	return mixedSafeValues{skip: -1}.SafeValue(p, q)
}

func TestCoverage(t *testing.T) {
	a := newAdapter()
	for _, typ := range []string{"predicate", "choice", "score"} {
		assert.True(t, a.Coverage(typ, fixture.LevelDocDerived).Covered, typ)
		assert.False(t, a.Coverage(typ, fixture.LevelCaptured).Covered, "%s：没有 captured 级 fixture", typ)
	}
	assert.False(t, a.Coverage("exotic", fixture.LevelDocDerived).Covered)
}

func TestParse_CountsAndRewriteAssembleReplaced(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	// mixedBody 题序：0=p(predicate), 1=c(choice:2), 2=s(score:2), 3=无名predicate, 4=yn(choice:2)
	require.Len(t, req.Questions, 5)
	assert.Equal(t, 0, req.Questions[0].OptionCount)
	assert.Equal(t, 2, req.Questions[1].OptionCount)
	assert.Equal(t, 3, req.Questions[2].LevelCount)
	assert.Equal(t, 2, req.Questions[4].OptionCount)

	// 替换下标 0（p），保留 1, 2, 3（含无名题）, 4，并追加注入题 __delens_risk
	rewritten, err := a.Rewrite(req, []domain.QuestionSpec{
		{Code: "risk", Kind: domain.KindBinary, Instructions: "判别风险"},
	}, []int{0})
	require.NoError(t, err)
	require.Len(t, rewritten.Questions, 5)
	assert.Equal(t, "c", rewritten.Questions[0].ID)
	assert.Equal(t, 0, rewritten.Questions[0].Index)
	assert.Equal(t, "", rewritten.Questions[2].ID)
	assert.Equal(t, "__delens_risk", rewritten.Questions[4].ID)
	assert.True(t, rewritten.Questions[4].Injected)

	// 上游只返回未替换的 a1, a2, a3, a4 与注入题 i0
	upstreamBody := response(usageFull, a1, a2, a3, a4, i0)

	// 缺被替换题的 override 时必须失败
	_, err = a.AssembleReplaced(req, rewritten, []int{0}, upstreamBody, map[int]adapter.Answer{})
	assert.Error(t, err)

	// 提供被替换题 0 的合成答案，还原 5 题原序且剥离注入题
	syn, err := a.Render(req, req.Questions[0], domain.StandardValue{Kind: domain.KindBinary, Probability: 1})
	require.NoError(t, err)
	assembled, err := a.AssembleReplaced(req, rewritten, []int{0}, upstreamBody, map[int]adapter.Answer{0: syn})
	require.NoError(t, err)
	want := response(usageFull, `{"type":"predicate","name":"p","probability":1}`, a1, a2, a3, a4)
	assert.JSONEq(t, string(want), string(assembled))
}
