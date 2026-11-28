package decisions_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 用于渲染/注入/组装测试的混合请求：predicate、choice、score、未命名 predicate、布尔 choice。
var mixedBody = body(`"文本"`, `[`+qPredicate+`,`+qChoice+`,`+qScore+`,{"type":"predicate","instructions":"无名"},`+qBoolChoice+`]`,
	`"prompt_cache_key":"k"`, `"safety_identifier":"u1"`)

func TestRender(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	require.False(t, req.Passthrough)

	tests := []struct {
		name  string
		index int
		value domain.StandardValue
		want  string
	}{
		{"predicate", 0, domain.StandardValue{Kind: domain.KindBinary, Probability: 0.25},
			`{"type":"predicate","name":"p","probability":0.25}`},
		{"未命名 predicate：name 为 null", 3, domain.StandardValue{Kind: domain.KindBinary, Probability: 0},
			`{"type":"predicate","name":null,"probability":0}`},
		{"choice 字符串，独热分布按选项原序", 1, domain.StandardValue{Kind: domain.KindCategorical, Selected: "b"},
			`{"type":"choice","name":"c","choice":"b","confidence":1,"probabilities":[{"value":"a","probability":0},{"value":"b","probability":1}]}`},
		{"choice 布尔", 4, domain.StandardValue{Kind: domain.KindCategorical, Selected: false},
			`{"type":"choice","name":"yn","choice":false,"confidence":1,"probabilities":[{"value":true,"probability":0},{"value":false,"probability":1}]}`},
		{"score，等级索引从 0 开始、标签保持顺序", 2, domain.StandardValue{Kind: domain.KindOrdinal, Level: 1},
			`{"type":"score","name":"s","score":1,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":0},{"value":1,"label":"中","probability":1},{"value":2,"label":"高","probability":0}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := req.Questions[tc.index]
			ans, err := a.Render(req, q, tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.index, ans.Index)
			assert.Equal(t, q.ID, ans.QuestionID)
			assert.JSONEq(t, tc.want, string(ans.Raw))
		})
	}
}

func TestRender_RejectsInvalidValues(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	tests := []struct {
		name  string
		index int
		value domain.StandardValue
	}{
		{"类型不符", 0, domain.StandardValue{Kind: domain.KindOrdinal, Level: 0}},
		{"概率大于 1", 0, domain.StandardValue{Kind: domain.KindBinary, Probability: 1.5}},
		{"概率为负", 0, domain.StandardValue{Kind: domain.KindBinary, Probability: -0.1}},
		{"选中值不在选项内", 1, domain.StandardValue{Kind: domain.KindCategorical, Selected: "z"}},
		{"字符串 true 不等于布尔 true", 4, domain.StandardValue{Kind: domain.KindCategorical, Selected: "true"}},
		{"等级越界", 2, domain.StandardValue{Kind: domain.KindOrdinal, Level: 3}},
		{"等级为负", 2, domain.StandardValue{Kind: domain.KindOrdinal, Level: -1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Render(req, req.Questions[tc.index], tc.value)
			assert.Error(t, err)
		})
	}

	_, err := a.Render(req, domain.Question{ID: "p", Index: 99, SourceType: "predicate", Kind: domain.KindBinary},
		domain.StandardValue{Kind: domain.KindBinary})
	assert.Error(t, err, "题序下标不存在")
}

var injectSpecs = []domain.QuestionSpec{
	{Code: "risk", Kind: domain.KindBinary, Instructions: "是否有风险"},
	{Code: "cat", Kind: domain.KindCategorical, Instructions: "选择",
		Options: []domain.OptionSpec{{Value: "a", Description: "A"}, {Value: true}}},
	{Code: "ord", Kind: domain.KindOrdinal, Instructions: "评级",
		Levels: []domain.LevelSpec{{Label: "低", Description: "d"}, {Label: "高"}}},
}

func TestInject_AppendsAndKeepsOtherFields(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	origRaw := append([]byte(nil), req.Raw...)

	inj, err := a.Inject(req, injectSpecs)
	require.NoError(t, err)
	assert.Equal(t, origRaw, req.Raw, "不得改动入参")
	assert.Len(t, req.Questions, 5)

	require.Len(t, inj.Questions, 8)
	assert.Equal(t, []domain.Question{
		{ID: "__delens_risk", Index: 5, SourceType: "predicate", Kind: domain.KindBinary, Injected: true},
		{ID: "__delens_cat", Index: 6, SourceType: "choice", Kind: domain.KindCategorical, Injected: true},
		{ID: "__delens_ord", Index: 7, SourceType: "score", Kind: domain.KindOrdinal, Injected: true},
	}, inj.Questions[5:])
	assert.Equal(t, req.Questions, inj.Questions[:5])
	assert.Equal(t, req.Payload, inj.Payload)
	assert.False(t, inj.Passthrough)

	var orig, got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(origRaw, &orig))
	require.NoError(t, json.Unmarshal(inj.Raw, &got))
	for _, k := range []string{"model", "input", "prompt_cache_key", "safety_identifier"} {
		assert.JSONEq(t, string(orig[k]), string(got[k]), "字段 %s 必须保持不变", k)
	}
	var origQs, gotQs []json.RawMessage
	require.NoError(t, json.Unmarshal(orig["questions"], &origQs))
	require.NoError(t, json.Unmarshal(got["questions"], &gotQs))
	require.Len(t, gotQs, 8)
	for i := range origQs {
		assert.JSONEq(t, string(origQs[i]), string(gotQs[i]), "调用方问题保持不变")
	}
	assert.JSONEq(t, `{"type":"predicate","name":"__delens_risk","instructions":"是否有风险"}`, string(gotQs[5]))
	assert.JSONEq(t, `{"type":"choice","name":"__delens_cat","instructions":"选择","choices":[{"value":"a","description":"A"},{"value":true}]}`, string(gotQs[6]))
	assert.JSONEq(t, `{"type":"score","name":"__delens_ord","instructions":"评级","levels":[{"label":"低","description":"d"},{"label":"高"}]}`, string(gotQs[7]))
}

func TestInject_Errors(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	t.Run("透传请求", func(t *testing.T) {
		pt := mustParse(t, body(`"x"`, `[`+qPredicate+`]`, `"stream":true`))
		_, err := a.Inject(pt, injectSpecs)
		assert.ErrorIs(t, err, adapter.ErrPassthrough)
	})

	t.Run("题数预算", func(t *testing.T) {
		full := mustParse(t, body(`"x"`, questionsOf(399)))
		_, err := a.Inject(full, injectSpecs[:1])
		require.NoError(t, err, "399 + 1 = 400 恰好在预算内")
		_, err = a.Inject(full, injectSpecs[:2])
		assert.ErrorIs(t, err, adapter.ErrBudgetExceeded)
	})

	bad := []struct {
		name  string
		specs []domain.QuestionSpec
	}{
		{"未知标准类型", []domain.QuestionSpec{{Code: "x", Kind: "exotic"}}},
		{"选项只有 1 项", []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical, Options: []domain.OptionSpec{{Value: "a"}}}}},
		{"选项值类型非法", []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical, Options: []domain.OptionSpec{{Value: 1}, {Value: 2}}}}},
		{"选项值重复", []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical, Options: []domain.OptionSpec{{Value: "a"}, {Value: "a"}}}}},
		{"等级只有 1 级", []domain.QuestionSpec{{Code: "x", Kind: domain.KindOrdinal, Levels: []domain.LevelSpec{{Label: "a"}}}}},
		{"分类 code 重复", []domain.QuestionSpec{{Code: "x", Kind: domain.KindBinary}, {Code: "x", Kind: domain.KindBinary}}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Inject(req, tc.specs)
			assert.Error(t, err)
		})
	}
}

func TestErrorResponse(t *testing.T) {
	a := newAdapter()
	tests := []struct {
		kind   adapter.ErrorKind
		status int
		typ    string
	}{
		{adapter.ErrBodyTooLarge, 413, "invalid_request_error"},
		{adapter.ErrInvalidJSON, 400, "invalid_request_error"},
		{adapter.ErrInvalidTraceID, 400, "invalid_request_error"},
		{adapter.ErrMethodNotAllowed, 405, "invalid_request_error"},
		{adapter.ErrUnsupportedMediaType, 415, "invalid_request_error"},
		{adapter.ErrNotReady, 503, "server_error"},
		{adapter.ErrUpstreamFailure, 502, "server_error"},
		{adapter.ErrInternal, 500, "server_error"},
	}
	require.Len(t, tests, len(adapter.AllErrorKinds()), "新增错误种类时须补充用例")
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			resp := a.ErrorResponse(tc.kind, "含有 敏感原文 的说明")
			assert.Equal(t, tc.status, resp.Status)
			assert.Equal(t, "application/json", resp.ContentType)
			var doc struct {
				Error struct {
					Message string  `json:"message"`
					Type    string  `json:"type"`
					Param   *string `json:"param"`
					Code    string  `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(resp.Body, &doc))
			assert.Equal(t, tc.typ, doc.Error.Type)
			assert.Equal(t, string(tc.kind), doc.Error.Code)
			assert.NotEmpty(t, doc.Error.Message)
			assert.NotContains(t, string(resp.Body), "敏感原文", "错误体不回显运维说明")
		})
	}
}
