package systemone_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// declared 按题号声明安全值；未出现的题号没有档案。
type declared map[string]domain.StandardValue

func (d declared) SafeValue(_ domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	v, ok := d[q.ID]
	return v, ok
}

var mixedBody = request(`"s"`, `{"n":`+qNoul+`,"c":`+qChoice+`,"s":`+qScore+`}`)

var mixedSafe = declared{
	"n": {Kind: domain.KindBinary, Probability: 0},
	"c": {Kind: domain.KindCategorical, Selected: "calm"},
	"s": {Kind: domain.KindOrdinal, Level: 0},
}

func mustParse(t *testing.T, body []byte) *domain.ParsedRequest {
	t.Helper()
	req, err := newAdapter().Parse(body, traceID)
	require.NoError(t, err)
	return req
}

func TestCoverage(t *testing.T) {
	a := newAdapter()
	assert.True(t, a.Coverage("noul", fixture.LevelDocDerived).Covered)
	assert.True(t, a.Coverage("choice", fixture.LevelDocDerived).Covered)
	assert.True(t, a.Coverage("score", fixture.LevelDocDerived).Covered)
	assert.False(t, a.Coverage("box", fixture.LevelDocDerived).Covered, "box 未核实")
	assert.False(t, a.Coverage("exotic", fixture.LevelDocDerived).Covered)
	assert.False(t, a.Coverage("noul", fixture.LevelCaptured).Covered, "没有 captured fixture")
}

func TestCanBypass(t *testing.T) {
	tests := []struct {
		name   string
		body   []byte
		safe   adapter.SafeValues
		min    fixture.Level
		ok     bool
		reason domain.RouteReason
		index  int
	}{
		{"三种类型都有已声明安全值", mixedBody, mixedSafe, fixture.LevelDocDerived, true, "", -1},
		{"min_level 提高到 captured 后无 fixture 满足", mixedBody, mixedSafe, fixture.LevelCaptured, false, domain.ReasonUnknownQuestionType, 0},
		{"缺少一个题的安全值", mixedBody, declared{
			"n": mixedSafe["n"], "s": mixedSafe["s"],
		}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 1},
		{"没有任何档案", mixedBody, declared{}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 0},
		{"安全值为 nil 视为无档案", mixedBody, nil, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 0},
		{"安全值类型与题目不符", mixedBody, declared{
			"n": {Kind: domain.KindCategorical, Selected: "calm"}, "c": mixedSafe["c"], "s": mixedSafe["s"],
		}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 0},
		{"noul 概率越界", mixedBody, declared{
			"n": {Kind: domain.KindBinary, Probability: 1.5}, "c": mixedSafe["c"], "s": mixedSafe["s"],
		}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 0},
		{"choice 选中值不在选项内", mixedBody, declared{
			"n": mixedSafe["n"], "c": {Kind: domain.KindCategorical, Selected: "excited"}, "s": mixedSafe["s"],
		}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 1},
		{"score 等级越界", mixedBody, declared{
			"n": mixedSafe["n"], "c": mixedSafe["c"], "s": {Kind: domain.KindOrdinal, Level: 3},
		}, fixture.LevelDocDerived, false, domain.ReasonSafeValueUndeclared, 2},
		{"未知类型", request(`"s"`, `{"q":{"type":"exotic"}}`), declared{"q": {Kind: domain.KindBinary}},
			fixture.LevelDocDerived, false, domain.ReasonUnknownQuestionType, -1},
		{"box 透传", request(`"s"`, `{"q":{"type":"box"}}`), declared{"q": {Kind: domain.KindBinary}},
			fixture.LevelDocDerived, false, domain.ReasonUnsupportedFeature, -1},
		{"流式透传", request(`"s"`, `{"q":`+qNoul+`}`, `"stream":true`), declared{"q": mixedSafe["n"]},
			fixture.LevelDocDerived, false, domain.ReasonUnsupportedFeature, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newAdapter()
			req := mustParse(t, tc.body)
			res := a.CanBypass(req, tc.safe, tc.min)
			assert.Equal(t, tc.ok, res.OK)
			assert.Equal(t, tc.reason, res.Reason)
			assert.Equal(t, tc.index, res.QuestionIndex)

			body, err := a.SafeResponse(req, tc.safe, tc.min)
			if tc.ok {
				require.NoError(t, err)
				assert.NotEmpty(t, body)
			} else {
				assert.ErrorIs(t, err, adapter.ErrCannotBypass, "不可短路时不得猜测安全值")
				assert.Nil(t, body)
			}
		})
	}
}

// 安全响应：model 回显、answers 按题号、usage 为零值、各题按已声明的安全值渲染。
func TestSafeResponse_Shape(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	body, err := a.SafeResponse(req, mixedSafe, fixture.LevelDocDerived)
	require.NoError(t, err)

	want := `{
	  "model": "jev-latest",
	  "answers": {
	    "n": {"type": "noul", "noul": 0},
	    "c": {"type": "choice", "choice": "calm", "confidence": 1, "probabilities": {"angry": 0, "calm": 1}},
	    "s": {"type": "score", "score": 0, "confidence": 1,
	          "legend": {"0": "低", "1": "中", "2": "高"}, "probabilities": {"0": 1, "1": 0, "2": 0}}
	  },
	  "usage": {"input_tokens": 0, "output_tokens": 0}
	}`
	assert.JSONEq(t, want, string(body))
}

func TestRender(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	q := func(i int) domain.Question { return req.Questions[i] }

	t.Run("noul", func(t *testing.T) {
		ans, err := a.Render(req, q(0), domain.StandardValue{Kind: domain.KindBinary, Probability: 0.25})
		require.NoError(t, err)
		assert.Equal(t, 0, ans.Index)
		assert.Equal(t, "n", ans.QuestionID)
		assert.JSONEq(t, `{"type":"noul","noul":0.25}`, string(ans.Raw))
	})
	t.Run("choice 选中第二项", func(t *testing.T) {
		ans, err := a.Render(req, q(1), domain.StandardValue{Kind: domain.KindCategorical, Selected: "angry"})
		require.NoError(t, err)
		assert.JSONEq(t, `{"type":"choice","choice":"angry","confidence":1,"probabilities":{"angry":1,"calm":0}}`, string(ans.Raw))
	})
	t.Run("score 选中最高等级", func(t *testing.T) {
		ans, err := a.Render(req, q(2), domain.StandardValue{Kind: domain.KindOrdinal, Level: 2})
		require.NoError(t, err)
		assert.JSONEq(t, `{"type":"score","score":2,"confidence":1,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0,"1":0,"2":1}}`, string(ans.Raw))
	})

	errCases := []struct {
		name string
		q    domain.Question
		v    domain.StandardValue
	}{
		{"noul 概率为负", q(0), domain.StandardValue{Kind: domain.KindBinary, Probability: -0.1}},
		{"noul 概率超过 1", q(0), domain.StandardValue{Kind: domain.KindBinary, Probability: 1.1}},
		{"值的类型与题目不符", q(0), domain.StandardValue{Kind: domain.KindOrdinal, Level: 0}},
		{"choice 选中值不在选项内", q(1), domain.StandardValue{Kind: domain.KindCategorical, Selected: "excited"}},
		{"score 等级为负", q(2), domain.StandardValue{Kind: domain.KindOrdinal, Level: -1}},
		{"score 等级越界", q(2), domain.StandardValue{Kind: domain.KindOrdinal, Level: 3}},
		{"题序下标不存在", domain.Question{ID: "x", Index: 9, SourceType: "noul", Kind: domain.KindBinary}, domain.StandardValue{Kind: domain.KindBinary}},
		{"题号与请求不符", domain.Question{ID: "other", Index: 0, SourceType: "noul", Kind: domain.KindBinary}, domain.StandardValue{Kind: domain.KindBinary}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Render(req, tc.q, tc.v)
			assert.Error(t, err)
		})
	}
}

// ToStandard 在本任务中只是最小实现（完整映射属于 TASK-12），这里只锁定它与 Render 往返一致，
// 以及明显的格式异常会返回 ErrMalformedAnswer。
func TestToStandard_Minimal(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	answer := func(i int, raw string) adapter.Answer {
		return adapter.Answer{Index: i, QuestionID: req.Questions[i].ID, Raw: json.RawMessage(raw)}
	}

	t.Run("noul", func(t *testing.T) {
		res, err := a.ToStandard(req, req.Questions[0], answer(0, `{"type":"noul","noul":0.98}`))
		require.NoError(t, err)
		require.NotNil(t, res.Binary)
		assert.Equal(t, domain.KindBinary, res.Kind)
		assert.Equal(t, "noul", res.SourceQuestionType)
		assert.InDelta(t, 0.98, res.Binary.Probability, 1e-9)
		assert.Equal(t, "noul", res.Binary.SourceType)
		assert.Nil(t, res.Binary.Confidence, "noul 没有置信度")
		assert.Equal(t, domain.ResultMetadata{SourceProtocol: domain.ProtocolSystemOne, SourceQuestionID: "n"}, res.Metadata)
	})
	t.Run("choice", func(t *testing.T) {
		res, err := a.ToStandard(req, req.Questions[1],
			answer(1, `{"type":"choice","choice":"calm","confidence":0.7,"probabilities":{"angry":0.2,"calm":0.8}}`))
		require.NoError(t, err)
		require.NotNil(t, res.Categorical)
		assert.Equal(t, "calm", res.Categorical.SelectedValue)
		assert.Equal(t, map[string]float64{"angry": 0.2, "calm": 0.8}, res.Categorical.Probabilities)
		require.NotNil(t, res.Categorical.Confidence)
		assert.InDelta(t, 0.7, *res.Categorical.Confidence, 1e-9)
	})
	t.Run("score", func(t *testing.T) {
		res, err := a.ToStandard(req, req.Questions[2],
			answer(2, `{"type":"score","score":1.7,"confidence":0.55,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}`))
		require.NoError(t, err)
		require.NotNil(t, res.Ordinal)
		assert.InDelta(t, 1.7, res.Ordinal.SelectedScore, 1e-9)
		assert.Equal(t, 3, res.Ordinal.LevelCount)
		assert.Equal(t, domain.ScoreExpectedValue, res.Ordinal.SourceScoreSemantics)
		assert.Equal(t, map[string]string{"0": "低", "1": "中", "2": "高"}, res.Ordinal.LevelLabels)
		assert.Equal(t, map[string]float64{"0": 0.1, "1": 0.1, "2": 0.8}, res.Ordinal.Probabilities)
	})

	malformed := []struct {
		name string
		i    int
		raw  string
	}{
		{"不是 JSON 对象", 0, `"x"`},
		{"type 与题目不符", 0, `{"type":"choice","noul":0.5}`},
		{"noul 缺失", 0, `{"type":"noul"}`},
		{"noul 越界", 0, `{"type":"noul","noul":1.2}`},
		{"choice 选中值不在选项内", 1, `{"type":"choice","choice":"excited","confidence":1,"probabilities":{"angry":0,"calm":1}}`},
		{"choice 概率键与选项不符", 1, `{"type":"choice","choice":"calm","confidence":1,"probabilities":{"x":1}}`},
		{"choice 缺少 probabilities", 1, `{"type":"choice","choice":"calm","confidence":1}`},
		{"score 缺失", 2, `{"type":"score","confidence":1,"probabilities":{"0":1,"1":0,"2":0}}`},
		{"score 越界", 2, `{"type":"score","score":3.5,"confidence":1,"probabilities":{"0":1,"1":0,"2":0}}`},
		{"score 概率键与等级不符", 2, `{"type":"score","score":1,"confidence":1,"probabilities":{"0":1}}`},
	}
	for _, tc := range malformed {
		t.Run("异常/"+tc.name, func(t *testing.T) {
			_, err := a.ToStandard(req, req.Questions[tc.i], answer(tc.i, tc.raw))
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}
