package systemone_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// objectEntries 按书写顺序返回 JSON 对象的成员。
func objectEntries(t testing.TB, raw []byte) (keys []string, values []json.RawMessage) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	_, err := dec.Token()
	require.NoError(t, err)
	for dec.More() {
		k, err := dec.Token()
		require.NoError(t, err)
		var v json.RawMessage
		require.NoError(t, dec.Decode(&v))
		keys, values = append(keys, k.(string)), append(values, v)
	}
	return keys, values
}

// questionKeys 按书写顺序返回请求体中题号表的键。
func questionKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	keys, values := objectEntries(t, raw)
	for i, k := range keys {
		if k == "questions" {
			qs, _ := objectEntries(t, values[i])
			return qs
		}
	}
	require.Fail(t, "请求体缺少 questions")
	return nil
}

func injectedQuestion(t *testing.T, raw []byte, id string) json.RawMessage {
	t.Helper()
	var doc struct {
		Questions map[string]json.RawMessage `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	q, ok := doc.Questions[id]
	require.True(t, ok, "改写后的请求体缺少题 %s", id)
	return q
}

var injectSpecs = []domain.QuestionSpec{
	{Code: "violence", Kind: domain.KindBinary, Instructions: "是否含暴力内容？"},
	{Code: "tone", Kind: domain.KindCategorical, Instructions: "语气？", Options: []domain.OptionSpec{
		{Value: "angry", Description: "愤怒"}, {Value: "calm"},
	}},
	{Code: "risk", Kind: domain.KindOrdinal, Instructions: "风险等级？", Levels: []domain.LevelSpec{
		{Label: "低", Description: "无风险"}, {Label: "中"}, {Label: "高", Description: "严重"},
	}},
}

func TestInject_AppendsInOrderAndRendersSpecs(t *testing.T) {
	a := newAdapter()
	body := request(`{"text":"你好"}`, `{"b":`+qNoul+`,"a":`+qChoice+`}`, `"stream":false`)
	orig := mustParse(t, body)
	origRaw := append([]byte(nil), orig.Raw...)

	inj, err := a.Inject(orig, injectSpecs)
	require.NoError(t, err)

	// 入参不被改动。
	assert.Equal(t, origRaw, orig.Raw)
	assert.Len(t, orig.Questions, 2)

	// 题序：调用方题保持原序，注入题追加在末尾。
	assert.Equal(t, []string{"b", "a", "__delens_violence", "__delens_tone", "__delens_risk"}, questionKeys(t, inj.Raw))
	assert.Equal(t, []domain.Question{
		{ID: "b", Index: 0, SourceType: "noul", Kind: domain.KindBinary},
		{ID: "a", Index: 1, SourceType: "choice", Kind: domain.KindCategorical, OptionCount: 2},
		{ID: "__delens_violence", Index: 2, SourceType: "noul", Kind: domain.KindBinary, Injected: true},
		{ID: "__delens_tone", Index: 3, SourceType: "choice", Kind: domain.KindCategorical, Injected: true},
		{ID: "__delens_risk", Index: 4, SourceType: "score", Kind: domain.KindOrdinal, Injected: true},
	}, inj.Questions)

	// 其余内容不变：模型、state、其他顶层字段、调用方题目原文。
	assert.Equal(t, orig.TraceID, inj.TraceID)
	assert.Equal(t, orig.Protocol, inj.Protocol)
	assert.Equal(t, orig.Model, inj.Model)
	assert.Equal(t, orig.Payload, inj.Payload)
	assert.False(t, inj.Passthrough)
	assert.True(t, strings.Contains(string(inj.Raw), qNoul) && strings.Contains(string(inj.Raw), qChoice), "调用方题目应原样保留")
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(inj.Raw, &doc))
	assert.JSONEq(t, `{"text":"你好"}`, string(doc["state"]))
	assert.JSONEq(t, `"jev-latest"`, string(doc["model"]))
	assert.JSONEq(t, `false`, string(doc["stream"]))

	// 注入题渲染为 System One 的题目定义。
	assert.JSONEq(t, `{"type":"noul","instructions":"是否含暴力内容？"}`, string(injectedQuestion(t, inj.Raw, "__delens_violence")))
	assert.JSONEq(t, `{"type":"choice","instructions":"语气？","criteria":{"angry":"愤怒","calm":"calm"}}`,
		string(injectedQuestion(t, inj.Raw, "__delens_tone")), "缺省的选项描述回退为选项名")
	assert.JSONEq(t, `{"type":"score","instructions":"风险等级？","criteria":["低：无风险","中","高：严重"]}`,
		string(injectedQuestion(t, inj.Raw, "__delens_risk")))
}

// 注入后的请求体占用了保留前缀，不能再经 Parse：Inject 直接给出带标记的解析结果。
func TestInject_ResultCannotBeReparsed(t *testing.T) {
	inj, err := newAdapter().Inject(mustParse(t, mixedBody), injectSpecs[:1])
	require.NoError(t, err)
	again, err := newAdapter().Parse(inj.Raw, traceID)
	require.NoError(t, err)
	assert.True(t, again.Passthrough)
	assert.Equal(t, domain.ReasonUnsupportedFeature, again.PassthroughReason)
}

func TestInject_BoolOptionsUseSerializedKeys(t *testing.T) {
	specs := []domain.QuestionSpec{{Code: "flag", Kind: domain.KindCategorical, Options: []domain.OptionSpec{
		{Value: true, Description: "是"}, {Value: false, Description: "否"},
	}}}
	inj, err := newAdapter().Inject(mustParse(t, mixedBody), specs)
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"choice","criteria":{"true":"是","false":"否"}}`, string(injectedQuestion(t, inj.Raw, "__delens_flag")))
}

func TestInject_Errors(t *testing.T) {
	a := newAdapter()
	spec := func(code string) domain.QuestionSpec {
		return domain.QuestionSpec{Code: code, Kind: domain.KindBinary, Instructions: "x"}
	}
	specs := func(n int) []domain.QuestionSpec {
		out := make([]domain.QuestionSpec, n)
		for i := range out {
			out[i] = spec("c" + string(rune('a'+i)))
		}
		return out
	}
	opts := func(n int) []domain.OptionSpec {
		out := make([]domain.OptionSpec, n)
		for i := range out {
			out[i] = domain.OptionSpec{Value: strings.Repeat("o", 1) + strings.Repeat("x", i)}
		}
		return out
	}
	levels := func(n int) []domain.LevelSpec { return make([]domain.LevelSpec, n) }

	three := mustParse(t, mixedBody) // 3 题

	t.Run("透传请求", func(t *testing.T) {
		pass := mustParse(t, request(`"s"`, `{"q":`+qNoul+`}`, `"stream":true`))
		_, err := a.Inject(pass, specs(1))
		assert.ErrorIs(t, err, adapter.ErrPassthrough)
	})
	t.Run("总题数正好 16 合法", func(t *testing.T) {
		inj, err := a.Inject(three, specs(13))
		require.NoError(t, err)
		assert.Len(t, inj.Questions, 16)
	})
	t.Run("总题数 17 超出预算", func(t *testing.T) {
		_, err := a.Inject(three, specs(14))
		assert.ErrorIs(t, err, adapter.ErrBudgetExceeded)
	})
	t.Run("重复的分类 code", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{spec("dup"), spec("dup")})
		assert.Error(t, err)
	})
	t.Run("未知问题类型", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: "exotic"}})
		assert.Error(t, err)
	})
	t.Run("categorical 无选项", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical}})
		assert.Error(t, err)
	})
	t.Run("categorical 选项超过 255", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical, Options: opts(256)}})
		assert.Error(t, err)
	})
	t.Run("categorical 序列化后键冲突", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical,
			Options: []domain.OptionSpec{{Value: true}, {Value: "true"}}}})
		assert.Error(t, err, "布尔 true 与字符串 \"true\" 序列化后键相同")
	})
	t.Run("categorical 选项值类型不支持", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindCategorical,
			Options: []domain.OptionSpec{{Value: 1}}}})
		assert.Error(t, err)
	})
	t.Run("ordinal 等级数 1（范围外）", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindOrdinal, Levels: levels(1)}})
		assert.Error(t, err)
	})
	t.Run("ordinal 等级数 11（范围外）", func(t *testing.T) {
		_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindOrdinal, Levels: levels(11)}})
		assert.Error(t, err)
	})
	t.Run("ordinal 等级数 2 与 10 合法", func(t *testing.T) {
		for _, n := range []int{2, 10} {
			_, err := a.Inject(three, []domain.QuestionSpec{{Code: "x", Kind: domain.KindOrdinal, Levels: levels(n)}})
			assert.NoError(t, err, "等级数 %d", n)
		}
	})
	t.Run("已注入过的请求再注入同 code", func(t *testing.T) {
		inj, err := a.Inject(three, []domain.QuestionSpec{spec("dup")})
		require.NoError(t, err)
		_, err = a.Inject(inj, []domain.QuestionSpec{spec("dup")})
		assert.Error(t, err)
	})
}

func TestParse_CountsAndRewriteAssembleReplaced(t *testing.T) {
	a := newAdapter()
	body := []byte(`{"model":"m","state":"hello","questions":{"q_noul":{"type":"noul","instructions":"风险？"},"q_choice":{"type":"choice","criteria":{"a":"好","b":"坏"}},"q_score":{"type":"score","criteria":["低","中","高"]}}}`)
	req, err := a.Parse(body, "tr-rewrite-1")
	require.NoError(t, err)
	require.False(t, req.Passthrough)

	// 验证 OptionCount / LevelCount 采集
	require.Len(t, req.Questions, 3)
	assert.Equal(t, 0, req.Questions[0].OptionCount)
	assert.Equal(t, 0, req.Questions[0].LevelCount)
	assert.Equal(t, 2, req.Questions[1].OptionCount)
	assert.Equal(t, 0, req.Questions[1].LevelCount)
	assert.Equal(t, 0, req.Questions[2].OptionCount)
	assert.Equal(t, 3, req.Questions[2].LevelCount)

	// 替换第 0 题（q_noul），保留 q_choice 和 q_score，注入 __delens_r1
	r1Spec := domain.QuestionSpec{Code: "r1", Kind: domain.KindBinary, Instructions: "是否涉诈？"}
	rewritten, err := a.Rewrite(req, []domain.QuestionSpec{r1Spec}, []int{0})
	require.NoError(t, err)
	require.Len(t, rewritten.Questions, 3)
	assert.Equal(t, "q_choice", rewritten.Questions[0].ID)
	assert.Equal(t, 0, rewritten.Questions[0].Index)
	assert.Equal(t, "q_score", rewritten.Questions[1].ID)
	assert.Equal(t, 1, rewritten.Questions[1].Index)
	assert.Equal(t, "__delens_r1", rewritten.Questions[2].ID)
	assert.True(t, rewritten.Questions[2].Injected)

	// 模拟上游响应（不含被替换的 q_noul，含未替换的 q_choice/q_score 和注入题 __delens_r1）
	upstreamBody := []byte(`{"model":"m","answers":{"q_choice":{"type":"choice","choice":"a","confidence":0.9,"probabilities":{"a":0.9,"b":0.1}},"q_score":{"type":"score","score":1,"confidence":0.8,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.8,"2":0.1}},"__delens_r1":{"type":"noul","noul":0.95}},"usage":{"total":1}}`)

	// 未提供被替换题的 override 必须报错
	_, err = a.AssembleReplaced(req, rewritten, []int{0}, upstreamBody, map[int]adapter.Answer{})
	assert.Error(t, err)

	// 提供被替换题（原下标 0）的合成答案，验证输出按原序还原 q_noul, q_choice, q_score 且剥离注入题
	syn, err := a.Render(req, req.Questions[0], domain.StandardValue{Kind: domain.KindBinary, Probability: 1})
	require.NoError(t, err)
	assembled, err := a.AssembleReplaced(req, rewritten, []int{0}, upstreamBody, map[int]adapter.Answer{0: syn})
	require.NoError(t, err)

	var resp struct {
		Answers map[string]json.RawMessage `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(assembled, &resp))
	assert.Len(t, resp.Answers, 3)
	assert.Contains(t, resp.Answers, "q_noul")
	assert.Contains(t, resp.Answers, "q_choice")
	assert.Contains(t, resp.Answers, "q_score")
	assert.NotContains(t, resp.Answers, "__delens_r1")
	assert.JSONEq(t, `{"type":"noul","noul":1}`, string(resp.Answers["q_noul"]))
}
