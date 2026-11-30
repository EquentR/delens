package systemone_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

const traceID = "systemone-test-1"

func newAdapter() adapter.ProtocolAdapter {
	return systemone.New(systemone.Deps{})
}

// 构造常用的题目片段。
const (
	qNoul   = `{"type":"noul","instructions":"是否违规？"}`
	qChoice = `{"type":"choice","instructions":"语气？","criteria":{"angry":"愤怒","calm":"平静"}}`
	qScore  = `{"type":"score","instructions":"紧急程度？","criteria":["低","中","高"]}`
)

func request(state, questions string, extra ...string) []byte {
	var sb strings.Builder
	fmt.Fprintf(&sb, `{"model":"jev-latest","state":%s,"questions":%s`, state, questions)
	for _, e := range extra {
		sb.WriteString("," + e)
	}
	sb.WriteString("}")
	return []byte(sb.String())
}

func manyQuestions(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf(`"q%d":%s`, i, qNoul)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func TestParse_ValidRequest(t *testing.T) {
	body := request(`{"text":"你好","meta":{"k":"v"}}`, `{"b":`+qNoul+`,"a":`+qChoice+`,"c":`+qScore+`}`)

	req, err := newAdapter().Parse(body, traceID)
	require.NoError(t, err)

	assert.False(t, req.Passthrough)
	assert.Empty(t, req.PassthroughReason)
	assert.Equal(t, traceID, req.TraceID)
	assert.Equal(t, domain.ProtocolSystemOne, req.Protocol)
	assert.Equal(t, "jev-latest", req.Model)
	assert.Equal(t, body, req.Raw)
	assert.Equal(t, map[string]any{"text": "你好", "meta": map[string]any{"k": "v"}}, req.Payload)
	// 题序是请求体中题号表的书写顺序，而不是字典序。
	assert.Equal(t, []domain.Question{
		{ID: "b", Index: 0, SourceType: "noul", Kind: domain.KindBinary},
		{ID: "a", Index: 1, SourceType: "choice", Kind: domain.KindCategorical, OptionCount: 2},
		{ID: "c", Index: 2, SourceType: "score", Kind: domain.KindOrdinal, LevelCount: 3},
	}, req.Questions)
}

func TestParse_StateShapes(t *testing.T) {
	tests := []struct {
		name  string
		state string
		ok    bool
	}{
		{"字符串", `"hello"`, true},
		{"对象", `{"a":1}`, true},
		{"数组", `["a","b"]`, true},
		{"数字", `1`, false},
		{"布尔", `true`, false},
		{"null", `null`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := newAdapter().Parse(request(tc.state, `{"q":`+qNoul+`}`), traceID)
			require.NoError(t, err)
			assert.Equal(t, !tc.ok, req.Passthrough)
			if !tc.ok {
				assert.Equal(t, domain.ReasonUnparseable, req.PassthroughReason)
			}
		})
	}
}

// 解析边界：每一行要么可短路候选（非透传），要么透传并给出原因码。不报错、不注入。
func TestParse_PassthroughClassification(t *testing.T) {
	tests := []struct {
		name   string
		body   []byte
		reason domain.RouteReason // 空表示不透传
	}{
		{"题数 16 合法", request(`"s"`, manyQuestions(16)), ""},
		{"题数 17 超出已核实子集", request(`"s"`, manyQuestions(17)), domain.ReasonUnsupportedFeature},
		{"未知类型", request(`"s"`, `{"q":{"type":"exotic","instructions":"x"}}`), domain.ReasonUnknownQuestionType},
		{"box 题", request(`"s"`, `{"q":{"type":"box","instructions":"x"}}`), domain.ReasonUnsupportedFeature},
		{"流式 true", request(`"s"`, `{"q":`+qNoul+`}`, `"stream":true`), domain.ReasonUnsupportedFeature},
		{"流式 false 合法", request(`"s"`, `{"q":`+qNoul+`}`, `"stream":false`), ""},
		{"流式非布尔", request(`"s"`, `{"q":`+qNoul+`}`, `"stream":"yes"`), domain.ReasonUnparseable},
		{"顶层 assets（图片）", request(`"s"`, `{"q":`+qNoul+`}`, `"assets":{"p":{"type":"image"}}`), domain.ReasonUnsupportedFeature},
		{"未核实的顶层字段", request(`"s"`, `{"q":`+qNoul+`}`, `"extra":1`), domain.ReasonUnsupportedFeature},
		{"题目 image 字段", request(`"s"`, `{"q":{"type":"noul","image":{"url":"http://x"}}}`), domain.ReasonUnsupportedFeature},
		{"题目 images 字段", request(`"s"`, `{"q":{"type":"noul","images":[{"url":"http://x"}]}}`), domain.ReasonUnsupportedFeature},
		{"题目未知字段", request(`"s"`, `{"q":{"type":"noul","bogus":1}}`), domain.ReasonUnsupportedFeature},
		{"结构化 instructions 未核实", request(`"s"`, `{"q":{"type":"noul","instructions":{"task":"x"}}}`), domain.ReasonUnsupportedFeature},
		{"无 instructions 合法", request(`"s"`, `{"q":{"type":"noul"}}`), ""},
		{"noul criteria 合法", request(`"s"`, `{"q":{"type":"noul","criteria":{"true":"是","false":"否"}}}`), ""},
		{"noul criteria 未知键", request(`"s"`, `{"q":{"type":"noul","criteria":{"maybe":"x"}}}`), domain.ReasonUnsupportedFeature},

		// score 等级数：共同子集 2–10（I-04）；0 级在两处文档中都无效。
		{"score 0 级", request(`"s"`, `{"q":{"type":"score","criteria":[]}}`), domain.ReasonUnparseable},
		{"score 1 级（仅 TypeSafe 允许）", request(`"s"`, `{"q":{"type":"score","criteria":["a"]}}`), domain.ReasonUnsupportedFeature},
		{"score 2 级", request(`"s"`, `{"q":{"type":"score","criteria":["a","b"]}}`), ""},
		{"score 10 级", request(`"s"`, `{"q":{"type":"score","criteria":["1","2","3","4","5","6","7","8","9","10"]}}`), ""},
		{"score 11 级（超出共同子集 2–10）", request(`"s"`, `{"q":{"type":"score","criteria":["1","2","3","4","5","6","7","8","9","10","11"]}}`), domain.ReasonUnsupportedFeature},
		{"score criteria 缺失", request(`"s"`, `{"q":{"type":"score"}}`), domain.ReasonUnparseable},
		{"score criteria 不是数组", request(`"s"`, `{"q":{"type":"score","criteria":{"a":"b"}}}`), domain.ReasonUnparseable},
		{"score 等级描述非字符串", request(`"s"`, `{"q":{"type":"score","criteria":["a",1]}}`), domain.ReasonUnparseable},
		{"score 结构化等级描述未核实", request(`"s"`, `{"q":{"type":"score","criteria":["a",{"x":1}]}}`), domain.ReasonUnsupportedFeature},

		// choice 选项数 1–255。
		{"choice 缺少 criteria", request(`"s"`, `{"q":{"type":"choice"}}`), domain.ReasonUnparseable},
		{"choice 空 criteria", request(`"s"`, `{"q":{"type":"choice","criteria":{}}}`), domain.ReasonUnparseable},
		{"choice criteria 不是对象", request(`"s"`, `{"q":{"type":"choice","criteria":["a"]}}`), domain.ReasonUnparseable},
		{"choice 描述为 null 未核实", request(`"s"`, `{"q":{"type":"choice","criteria":{"a":null}}}`), domain.ReasonUnsupportedFeature},
		{"choice 描述类型错误", request(`"s"`, `{"q":{"type":"choice","criteria":{"a":1}}}`), domain.ReasonUnparseable},

		// 结构无效：原样透传由上游返回原生错误，不在本地造错误体（ADR-0007 第 6 条）。
		{"顶层重复键", []byte(`{"model":"m","model":"n","state":"s","questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"题号表重复题号", []byte(`{"model":"m","state":"s","questions":{"q":` + qNoul + `,"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"题目对象重复键", []byte(`{"model":"m","state":"s","questions":{"q":{"type":"noul","type":"noul"}}}`), domain.ReasonUnparseable},
		{"state 内重复键（抽取歧义）", []byte(`{"model":"m","state":{"a":"x","a":"y"},"questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"字段名大小写敏感：Model", []byte(`{"Model":"m","state":"s","questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"字段名大小写敏感：Questions", []byte(`{"model":"m","state":"s","Questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"题目字段大小写敏感：Type", []byte(`{"model":"m","state":"s","questions":{"q":{"Type":"noul"}}}`), domain.ReasonUnparseable},
		{"缺少 model", []byte(`{"state":"s","questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"model 非字符串", []byte(`{"model":1,"state":"s","questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"缺少 state", []byte(`{"model":"m","questions":{"q":` + qNoul + `}}`), domain.ReasonUnparseable},
		{"缺少 questions", []byte(`{"model":"m","state":"s"}`), domain.ReasonUnparseable},
		{"questions 为空对象", request(`"s"`, `{}`), domain.ReasonUnparseable},
		{"questions 是数组", request(`"s"`, `[`+qNoul+`]`), domain.ReasonUnparseable},
		{"题目不是对象", request(`"s"`, `{"q":"noul"}`), domain.ReasonUnparseable},
		{"题目缺少 type", request(`"s"`, `{"q":{"instructions":"x"}}`), domain.ReasonUnparseable},
		{"type 非字符串", request(`"s"`, `{"q":{"type":1}}`), domain.ReasonUnparseable},
		{"顶层是数组", []byte(`[1,2]`), domain.ReasonUnparseable},
		{"顶层是字符串", []byte(`"hello"`), domain.ReasonUnparseable},

		// 注入命名空间（ADR-0007 第 3 条）。
		{"题号占用保留前缀", request(`"s"`, `{"__delens_x":`+qNoul+`}`), domain.ReasonUnsupportedFeature},

		// multipart：Parse 只看得到请求体，按其起始的边界与 Content-Disposition 识别。
		{"multipart 表单", []byte("--b0\r\nContent-Disposition: form-data; name=\"request\"\r\nContent-Type: application/json\r\n\r\n{}\r\n--b0--\r\n"), domain.ReasonUnsupportedFeature},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := newAdapter().Parse(tc.body, traceID)
			require.NoError(t, err, "透传不是错误")
			if tc.reason == "" {
				assert.False(t, req.Passthrough, "不应透传，原因 %q", req.PassthroughReason)
				return
			}
			assert.True(t, req.Passthrough)
			assert.Equal(t, tc.reason, req.PassthroughReason)
			assert.Equal(t, tc.body, req.Raw, "透传请求必须保留原始请求体")
		})
	}
}

// 题数上限正好 16：第 16 题仍是可短路候选，17 题则整体透传。
func TestParse_QuestionBudgetBoundary(t *testing.T) {
	req, err := newAdapter().Parse(request(`"s"`, manyQuestions(16)), traceID)
	require.NoError(t, err)
	require.False(t, req.Passthrough)
	assert.Len(t, req.Questions, 16)
}

// 透传请求仍尽量保留可解析的信息（模型、题目），供路由统计与审计使用。
func TestParse_PassthroughKeepsBestEffortInfo(t *testing.T) {
	req, err := newAdapter().Parse(request(`"s"`, `{"q1":`+qNoul+`,"q2":{"type":"exotic"}}`), traceID)
	require.NoError(t, err)
	require.True(t, req.Passthrough)
	assert.Equal(t, "jev-latest", req.Model)
	assert.Equal(t, "s", req.Payload)
	require.Len(t, req.Questions, 2)
	assert.Equal(t, domain.KindBinary, req.Questions[0].Kind)
	assert.Empty(t, req.Questions[1].Kind)
	assert.Equal(t, "exotic", req.Questions[1].SourceType)
}

// 本地拒绝仅限无法转发的情形（ADR-0007 第 6 条）。
func TestParse_LocalRejections(t *testing.T) {
	huge := make([]byte, systemone.MaxBodyBytes+1)
	for i := range huge {
		huge[i] = ' '
	}
	tests := []struct {
		name  string
		body  []byte
		trace string
		kind  adapter.ErrorKind
	}{
		{"非 JSON", []byte(`{not json`), traceID, adapter.ErrInvalidJSON},
		{"空请求体", nil, traceID, adapter.ErrInvalidJSON},
		{"JSON 之后有多余内容", []byte(`{} {}`), traceID, adapter.ErrInvalidJSON},
		{"请求体超限", huge, traceID, adapter.ErrBodyTooLarge},
		{"trace id 非法", request(`"s"`, `{"q":`+qNoul+`}`), "bad id!", adapter.ErrInvalidTraceID},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newAdapter().Parse(tc.body, tc.trace)
			var rej *adapter.RejectError
			require.ErrorAs(t, err, &rej)
			assert.Equal(t, tc.kind, rej.Kind)
			assert.NotContains(t, rej.Detail, "not json", "错误说明不得包含请求原文")
		})
	}
}

func TestMeta(t *testing.T) {
	a := newAdapter()
	assert.Equal(t, domain.ProtocolSystemOne, a.Protocol())
	assert.Equal(t, "/v1/systemone", a.Path())
	assert.Equal(t, adapter.Limits{MaxBodyBytes: 1 << 20, MaxQuestions: 16}, a.Limits())
	// state 全部是调用方内容，没有协议元数据键：跳过任何键都会让被跳过的内容绕过规则扫描。
	assert.Empty(t, a.SkipKeys())
}

// 畸形但合法的 JSON 不得导致 panic，且一律是透传而不是错误。
func TestParse_OddButValidJSONDoesNotPanic(t *testing.T) {
	bodies := []string{
		`null`, `0`, `true`, `{}`, `{"questions":null}`, `{"questions":{"a":null}}`,
		`{"model":"m","state":"s","questions":{"a":[]}}`,
		`{"model":"m","state":"s","questions":{"a":{"type":"choice","criteria":null}}}`,
		`{"model":"m","state":"s","questions":{"a":{"type":"score","criteria":null}}}`,
		`{"model":"m","state":"s","questions":{"a":{"type":"noul","criteria":null}}}`,
		`{"model":"m","state":"s","questions":{"a":{"type":"noul","criteria":[]}}}`,
		`{"model":"m","state":"s","questions":{"":{"type":"noul"}}}`,
		strings.Repeat(`[`, 500) + strings.Repeat(`]`, 500),
		`{"model":"m","state":` + strings.Repeat(`[`, 500) + strings.Repeat(`]`, 500) + `,"questions":{"q":` + qNoul + `}}`,
	}
	for _, b := range bodies {
		require.NotPanics(t, func() {
			req, err := newAdapter().Parse([]byte(b), traceID)
			require.NoError(t, err, b)
			if req.Passthrough {
				assert.NotEmpty(t, req.PassthroughReason, b)
			}
		}, b)
	}
}

// 共享注册表：插件把自己的 fixture 注册进去，供覆盖率报告使用；同一注册表不能重复创建插件。
func TestNew_SharedRegistry(t *testing.T) {
	reg := fixture.NewRegistry()
	a := systemone.New(systemone.Deps{Registry: reg})
	assert.True(t, reg.Coverage("systemone", "noul", fixture.LevelDocDerived).Covered)
	assert.True(t, a.Coverage("noul", fixture.LevelDocDerived).Covered)

	assert.Panics(t, func() { systemone.New(systemone.Deps{Registry: reg}) })
}
