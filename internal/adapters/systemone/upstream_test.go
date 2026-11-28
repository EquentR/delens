package systemone_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// injectedRequest 返回含 2 个调用方题（b、a）与 2 个注入题的请求，以及对应的上游响应。
func injectedRequest(t *testing.T) (orig, inj *domain.ParsedRequest, upstream []byte) {
	t.Helper()
	orig = mustParse(t, request(`"s"`, `{"b":`+qNoul+`,"a":`+qChoice+`}`))
	var err error
	inj, err = newAdapter().Inject(orig, []domain.QuestionSpec{injectSpecs[0], injectSpecs[1]})
	require.NoError(t, err)
	// 上游的 answers 书写顺序与请求不同，且带有 DeLens 不理解的字段：组装不得依赖它们。
	upstream = []byte(`{
	  "model": "decision-model",
	  "request_id": "req-1",
	  "answers": {
	    "__delens_tone": {"type":"choice","choice":"calm","confidence":0.9,"probabilities":{"angry":0.1,"calm":0.9}},
	    "a": {"type":"choice","choice":"angry","confidence":0.6,"probabilities":{"angry":0.7,"calm":0.3}},
	    "__delens_violence": {"type":"noul","noul":0.4},
	    "b": {"type":"noul","noul":0.98}
	  },
	  "usage": {"input_tokens": 120, "output_tokens": 12},
	  "latency_ms": 33
	}`)
	return orig, inj, upstream
}

func TestParseUpstream_SeparatesCallerAndInjected(t *testing.T) {
	_, inj, upstream := injectedRequest(t)

	ua, err := newAdapter().ParseUpstream(inj, upstream)
	require.NoError(t, err)

	require.Len(t, ua.Caller, 2)
	assert.Equal(t, 0, ua.Caller[0].Index)
	assert.Equal(t, "b", ua.Caller[0].QuestionID, "调用方答案按请求原序，而不是上游的书写顺序")
	assert.JSONEq(t, `{"type":"noul","noul":0.98}`, string(ua.Caller[0].Raw))
	assert.Equal(t, 1, ua.Caller[1].Index)
	assert.Equal(t, "a", ua.Caller[1].QuestionID)

	require.Len(t, ua.Injected, 2)
	tone := ua.Injected["__delens_tone"]
	assert.Equal(t, 3, tone.Index)
	assert.JSONEq(t, `{"type":"choice","choice":"calm","confidence":0.9,"probabilities":{"angry":0.1,"calm":0.9}}`, string(tone.Raw))
	assert.Equal(t, 2, ua.Injected["__delens_violence"].Index)
}

func TestParseUpstream_Errors(t *testing.T) {
	_, inj, _ := injectedRequest(t)
	tests := []struct {
		name string
		body string
		ok   bool // 为 true 时不应出错
	}{
		{"注入题答案缺失由调用方按分类策略处理，不算错误",
			`{"model":"m","answers":{"a":{"type":"choice"},"b":{"type":"noul"}},"usage":{}}`, true},
		{"调用方答案缺失", `{"model":"m","answers":{"b":{"type":"noul","noul":1}},"usage":{}}`, false},
		{"没有 answers", `{"model":"m","usage":{}}`, false},
		{"answers 不是对象", `{"model":"m","answers":[],"usage":{}}`, false},
		{"answers 重复键", `{"model":"m","answers":{"b":{},"b":{},"a":{}},"usage":{}}`, false},
		{"不是 JSON", `oops`, false},
		{"顶层不是对象", `[]`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newAdapter().ParseUpstream(inj, []byte(tc.body))
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestAssemble_StripsInjectedAndKeepsCallerAnswers(t *testing.T) {
	_, inj, upstream := injectedRequest(t)

	out, err := newAdapter().Assemble(inj, upstream, nil)
	require.NoError(t, err)

	// 注入题答案被剥离，调用方答案数量、键与内容不变；其余字段（含 usage）原样保留。
	assert.JSONEq(t, `{
	  "model": "decision-model",
	  "request_id": "req-1",
	  "answers": {
	    "b": {"type":"noul","noul":0.98},
	    "a": {"type":"choice","choice":"angry","confidence":0.6,"probabilities":{"angry":0.7,"calm":0.3}}
	  },
	  "usage": {"input_tokens": 120, "output_tokens": 12},
	  "latency_ms": 33
	}`, string(out))
	assert.NotContains(t, string(out), "__delens_")

	// 调用方答案按请求原序输出。
	keys, _ := objectEntries(t, mustField(t, out, "answers"))
	assert.Equal(t, []string{"b", "a"}, keys)
}

func mustField(t *testing.T, raw []byte, name string) json.RawMessage {
	t.Helper()
	keys, values := objectEntries(t, raw)
	for i, k := range keys {
		if k == name {
			return values[i]
		}
	}
	require.Fail(t, "缺少字段 "+name)
	return nil
}

func TestAssemble_OverridesCallerAnswerOnly(t *testing.T) {
	a := newAdapter()
	_, inj, upstream := injectedRequest(t)

	override, err := a.Render(inj, inj.Questions[0], domain.StandardValue{Kind: domain.KindBinary, Probability: 0})
	require.NoError(t, err)

	out, err := a.Assemble(inj, upstream, map[int]adapter.Answer{0: override})
	require.NoError(t, err)
	answers := mustField(t, out, "answers")
	assert.JSONEq(t, `{
	  "b": {"type":"noul","noul":0},
	  "a": {"type":"choice","choice":"angry","confidence":0.6,"probabilities":{"angry":0.7,"calm":0.3}}
	}`, string(answers))

	for _, bad := range []int{2, 3, 4, -1} { // 注入题与不存在的下标
		_, err := a.Assemble(inj, upstream, map[int]adapter.Answer{bad: override})
		assert.Error(t, err, "下标 %d 不是调用方问题", bad)
	}
}

func TestAssemble_Errors(t *testing.T) {
	_, inj, _ := injectedRequest(t)
	tests := []struct {
		name, body string
	}{
		{"调用方答案缺失", `{"model":"m","answers":{"b":{"type":"noul","noul":1}},"usage":{}}`},
		{"不是 JSON", `oops`},
		{"没有 answers", `{"model":"m"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newAdapter().Assemble(inj, []byte(tc.body), nil)
			assert.Error(t, err)
		})
	}
}

// 上游多返回了未请求的 __delens_ 答案，同样必须被剥离，不得泄漏给调用方。
func TestAssemble_DropsUnrequestedInjectedAnswers(t *testing.T) {
	orig := mustParse(t, request(`"s"`, `{"b":`+qNoul+`}`))
	body := `{"model":"m","answers":{"b":{"type":"noul","noul":1},"__delens_ghost":{"type":"noul","noul":1}},"usage":{}}`
	out, err := newAdapter().Assemble(orig, []byte(body), nil)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "__delens_")
}

func TestErrorResponse(t *testing.T) {
	a := newAdapter()
	tests := []struct {
		kind   adapter.ErrorKind
		status int
	}{
		{adapter.ErrBodyTooLarge, 413},
		{adapter.ErrInvalidJSON, 400},
		{adapter.ErrInvalidTraceID, 400},
		{adapter.ErrMethodNotAllowed, 405},
		{adapter.ErrUnsupportedMediaType, 415},
		{adapter.ErrNotReady, 503},
		{adapter.ErrUpstreamFailure, 502},
		{adapter.ErrInternal, 500},
	}
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			res := a.ErrorResponse(tc.kind, "说明文字")
			assert.Equal(t, tc.status, res.Status)
			assert.Equal(t, "application/json", res.ContentType)
			// 形状取自 OpenAPI 的 HTTPBadRequestError：{"detail": 字符串}（I-01：不承诺字节级兼容）。
			assert.JSONEq(t, `{"detail":"说明文字"}`, string(res.Body))
			assert.Equal(t, res, a.ErrorResponse(tc.kind, "说明文字"), "同一输入输出稳定")
		})
	}
	t.Run("detail 为空时给出默认说明", func(t *testing.T) {
		for _, kind := range adapter.AllErrorKinds() {
			var body struct {
				Detail string `json:"detail"`
			}
			require.NoError(t, json.Unmarshal(a.ErrorResponse(kind, "").Body, &body))
			assert.NotEmpty(t, body.Detail, string(kind))
		}
	})
	t.Run("detail 中的特殊字符被正确转义", func(t *testing.T) {
		res := a.ErrorResponse(adapter.ErrInternal, "带\"引号\"与换行\n")
		var body struct {
			Detail string `json:"detail"`
		}
		require.NoError(t, json.Unmarshal(res.Body, &body))
		assert.Equal(t, "带\"引号\"与换行\n", body.Detail)
	})
}
