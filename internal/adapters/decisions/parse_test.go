package decisions_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/extract"
)

const trace = "trace-1"

func newAdapter() adapter.ProtocolAdapter { return decisions.New(decisions.Deps{}) }

func mustParse(t testing.TB, body []byte) *domain.ParsedRequest {
	t.Helper()
	req, err := newAdapter().Parse(body, trace)
	require.NoError(t, err)
	return req
}

// 构造请求片段。
const (
	qPredicate  = `{"type":"predicate","name":"p","instructions":"是否违规"}`
	qChoice     = `{"type":"choice","name":"c","instructions":"选类别","choices":[{"value":"a","description":"类别 A"},{"value":"b"}]}`
	qBoolChoice = `{"type":"choice","name":"yn","instructions":"是否","choices":[{"value":true},{"value":false}]}`
	qScore      = `{"type":"score","name":"s","instructions":"评级","levels":[{"label":"低","description":"d0"},{"label":"中"},{"label":"高"}]}`
)

// body 组装请求：model 与 input 固定，questions 与额外顶层字段由调用方给出。
func body(input, questions string, extra ...string) []byte {
	parts := []string{`"model":"m"`, `"input":` + input, `"questions":` + questions}
	parts = append(parts, extra...)
	return []byte("{" + strings.Join(parts, ",") + "}")
}

func questionsOf(n int) string {
	qs := make([]string, n)
	for i := range qs {
		qs[i] = fmt.Sprintf(`{"type":"predicate","name":"q%d","instructions":"x"}`, i)
	}
	return "[" + strings.Join(qs, ",") + "]"
}

func TestParse_Valid(t *testing.T) {
	req := mustParse(t, body(`"你好"`, `[`+qPredicate+`,`+qChoice+`,`+qScore+`]`))
	assert.False(t, req.Passthrough)
	assert.Equal(t, domain.ProtocolDecisions, req.Protocol)
	assert.Equal(t, trace, req.TraceID)
	assert.Equal(t, "m", req.Model)
	assert.Equal(t, "你好", req.Payload)
	assert.Equal(t, []domain.Question{
		{ID: "p", Index: 0, SourceType: "predicate", Kind: domain.KindBinary},
		{ID: "c", Index: 1, SourceType: "choice", Kind: domain.KindCategorical, OptionCount: 2},
		{ID: "s", Index: 2, SourceType: "score", Kind: domain.KindOrdinal, LevelCount: 3},
	}, req.Questions)
}

func TestParse_QuestionCountBoundaries(t *testing.T) {
	tests := []struct {
		name        string
		questions   string
		passthrough bool
	}{
		{"1 题", questionsOf(1), false},
		{"400 题", questionsOf(400), false},
		{"401 题", questionsOf(401), true},
		{"0 题", `[]`, true},
		{"不是数组", `{"a":1}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := mustParse(t, body(`"x"`, tc.questions))
			assert.Equal(t, tc.passthrough, req.Passthrough)
			if tc.passthrough {
				assert.Equal(t, domain.ReasonUnparseable, req.PassthroughReason)
				assert.Empty(t, req.Questions)
			}
		})
	}
}

func TestParse_UnnamedQuestionHasEmptyID(t *testing.T) {
	req := mustParse(t, body(`"x"`, `[{"type":"predicate","instructions":"x"}]`))
	require.False(t, req.Passthrough)
	assert.Equal(t, "", req.Questions[0].ID)
}

func TestParse_BoolChoiceAccepted(t *testing.T) {
	req := mustParse(t, body(`"x"`, `[`+qBoolChoice+`]`))
	assert.False(t, req.Passthrough)
	assert.Equal(t, domain.KindCategorical, req.Questions[0].Kind)
}

func TestParse_OptionalFieldsAreKept(t *testing.T) {
	raw := body(`"x"`, `[`+qPredicate+`]`,
		`"prompt_cache_key":"k"`, `"prompt_cache_options":{"mode":"implicit","ttl":"30m"}`, `"safety_identifier":"u1"`)
	req := mustParse(t, raw)
	assert.False(t, req.Passthrough)
	assert.Equal(t, raw, req.Raw, "解析不得改动原始请求体")
}

func TestParse_PassthroughClassification(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		reason domain.RouteReason
	}{
		// 不支持的特性 → UNSUPPORTED_FEATURE。
		{"顶层 stream", string(body(`"x"`, `[`+qPredicate+`]`, `"stream":true`)), domain.ReasonUnsupportedFeature},
		{"未知顶层字段", string(body(`"x"`, `[`+qPredicate+`]`, `"tools":[]`)), domain.ReasonUnsupportedFeature},
		{"input 含图片", string(body(`[{"role":"user","content":[{"type":"input_image","image_url":"https://x/y.png"}]}]`, `[`+qPredicate+`]`)), domain.ReasonUnsupportedFeature},
		{"input 含文件", string(body(`[{"role":"user","content":[{"type":"input_file","file_id":"f"}]}]`, `[`+qPredicate+`]`)), domain.ReasonUnsupportedFeature},
		{"instructions 含图片", string(body(`"x"`, `[{"type":"predicate","instructions":[{"type":"input_text","text":"a"},{"type":"input_image","image_url":"https://x/y.png"}]}]`)), domain.ReasonUnsupportedFeature},
		{"问题含未知字段", string(body(`"x"`, `[{"type":"predicate","instructions":"x","extra":1}]`)), domain.ReasonUnsupportedFeature},
		{"predicate 带 choices", string(body(`"x"`, `[{"type":"predicate","instructions":"x","choices":[]}]`)), domain.ReasonUnsupportedFeature},
		{"占用保留前缀", string(body(`"x"`, `[{"type":"predicate","name":"__delens_x","instructions":"x"}]`)), domain.ReasonUnsupportedFeature},
		// 未知问题类型 → UNKNOWN_QUESTION_TYPE。
		{"未知问题类型", string(body(`"x"`, `[`+qPredicate+`,{"type":"exotic","instructions":"x"}]`)), domain.ReasonUnknownQuestionType},
		// 结构无效 → UNPARSEABLE。
		{"JSON 数组根", `[1,2]`, domain.ReasonUnparseable},
		{"JSON 标量根", `42`, domain.ReasonUnparseable},
		{"缺 model", `{"input":"x","questions":[` + qPredicate + `]}`, domain.ReasonUnparseable},
		{"缺 input", `{"model":"m","questions":[` + qPredicate + `]}`, domain.ReasonUnparseable},
		{"缺 questions", `{"model":"m","input":"x"}`, domain.ReasonUnparseable},
		{"input 类型错误", string(body(`42`, `[`+qPredicate+`]`)), domain.ReasonUnparseable},
		{"可选字段类型错误", string(body(`"x"`, `[`+qPredicate+`]`, `"safety_identifier":5`)), domain.ReasonUnparseable},
		{"缺 type", string(body(`"x"`, `[{"instructions":"x"}]`)), domain.ReasonUnparseable},
		{"缺 instructions", string(body(`"x"`, `[{"type":"predicate"}]`)), domain.ReasonUnparseable},
		{"name 为 null", string(body(`"x"`, `[{"type":"predicate","name":null,"instructions":"x"}]`)), domain.ReasonUnparseable},
		{"choice 只有 1 项", string(body(`"x"`, `[{"type":"choice","instructions":"x","choices":[{"value":"a"}]}]`)), domain.ReasonUnparseable},
		{"choice 值重复", string(body(`"x"`, `[{"type":"choice","instructions":"x","choices":[{"value":"a"},{"value":"a"}]}]`)), domain.ReasonUnparseable},
		{"choice 值为数字", string(body(`"x"`, `[{"type":"choice","instructions":"x","choices":[{"value":1},{"value":2}]}]`)), domain.ReasonUnparseable},
		{"score 只有 1 级", string(body(`"x"`, `[{"type":"score","instructions":"x","levels":[{"label":"a"}]}]`)), domain.ReasonUnparseable},
		{"score 11 级", string(body(`"x"`, `[{"type":"score","instructions":"x","levels":[`+strings.TrimSuffix(strings.Repeat(`{"label":"l"},`, 11), ",")+`]}]`)), domain.ReasonUnparseable},
		{"score 缺 label", string(body(`"x"`, `[{"type":"score","instructions":"x","levels":[{"label":"a"},{}]}]`)), domain.ReasonUnparseable},
		{"重复键：顶层", `{"model":"m","model":"n","input":"x","questions":[` + qPredicate + `]}`, domain.ReasonUnparseable},
		{"重复键：问题内", string(body(`"x"`, `[{"type":"predicate","type":"choice","instructions":"x"}]`)), domain.ReasonUnparseable},
		{"重复键：input 内", string(body(`{"a":1,"a":2}`, `[`+qPredicate+`]`)), domain.ReasonUnparseable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := newAdapter().Parse([]byte(tc.raw), trace)
			require.NoError(t, err, "能转发的请求不得本地拒绝（ADR-0007 第 6 条）")
			assert.True(t, req.Passthrough)
			assert.Equal(t, tc.reason, req.PassthroughReason)
			assert.Equal(t, []byte(tc.raw), req.Raw, "透传请求的原始体必须逐字节保留")
		})
	}
}

func TestParse_Rejections(t *testing.T) {
	a := newAdapter()
	big := make([]byte, decisions.MaxBodyBytes+1)
	for i := range big {
		big[i] = ' '
	}
	tests := []struct {
		name  string
		raw   []byte
		trace string
		kind  adapter.ErrorKind
	}{
		{"体积超限", big, trace, adapter.ErrBodyTooLarge},
		{"非法 JSON", []byte(`{not json`), trace, adapter.ErrInvalidJSON},
		{"空请求体", nil, trace, adapter.ErrInvalidJSON},
		{"尾随垃圾", []byte(`{} x`), trace, adapter.ErrInvalidJSON},
		{"非法 trace id", body(`"x"`, `[`+qPredicate+`]`), "bad id!", adapter.ErrInvalidTraceID},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Parse(tc.raw, tc.trace)
			var rej *adapter.RejectError
			require.ErrorAs(t, err, &rej)
			assert.Equal(t, tc.kind, rej.Kind)
		})
	}
}

func TestParse_BodyAtLimitIsAccepted(t *testing.T) {
	raw := body(`"x"`, `[`+qPredicate+`]`)
	padded := append(raw, make([]byte, decisions.MaxBodyBytes-len(raw))...)
	for i := len(raw); i < len(padded); i++ {
		padded[i] = ' '
	}
	_, err := newAdapter().Parse(padded, trace)
	require.NoError(t, err)
}

// 元数据键清单（I-03）：抽取时跳过角色、类型、ID 等，但 input_json 的 data 是调用方数据，
// 其中恰好叫 role/type 的键不得让内容逃过扫描。
func TestExtract_MetadataKeysSkippedButJSONDataScanned(t *testing.T) {
	a := newAdapter()
	input := `[
	  {"role":"user","type":"message","content":[
	    {"type":"input_text","text":"用户文本"},
	    {"type":"input_json","data":{"role":"藏在 role 里的文本","type":"藏在 type 里的文本","note":"普通数据"}}]},
	  {"type":"function_call","call_id":"call-1","id":"fc-1","name":"lookup","arguments":"{\"q\":\"参数文本\"}","status":"completed"},
	  {"type":"function_call_output","call_id":"call-1","output":"工具输出文本"}
	]`
	req := mustParse(t, body(input, `[`+qPredicate+`]`))
	require.False(t, req.Passthrough)

	skip := map[string]struct{}{}
	for _, k := range a.SkipKeys() {
		skip[k] = struct{}{}
	}
	text := extract.Extract(req.Payload, extract.Options{SkipKeys: skip}).Text

	for _, want := range []string{"用户文本", "藏在 role 里的文本", "藏在 type 里的文本", "普通数据", "参数文本", "工具输出文本", "lookup"} {
		assert.Contains(t, text, want)
	}
	for _, unwanted := range []string{"user", "message", "input_text", "call-1", "fc-1", "completed", "function_call"} {
		assert.NotContains(t, text, unwanted, "元数据值不应被抽取")
	}
}
