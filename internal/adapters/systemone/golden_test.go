package systemone_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// fixtureIndex 按 (questionType, kind) 索引已验证的 fixture。
func verifiedFixtures(t *testing.T) map[string]map[fixture.Kind]fixture.Fixture {
	t.Helper()
	set, err := systemone.Fixtures()
	require.NoError(t, err)
	out := map[string]map[fixture.Kind]fixture.Fixture{}
	for _, f := range set.All() {
		if f.Status != fixture.StatusVerified || f.QuestionType == "" {
			continue
		}
		if out[f.QuestionType] == nil {
			out[f.QuestionType] = map[fixture.Kind]fixture.Fixture{}
		}
		out[f.QuestionType][f.Kind] = f
	}
	return out
}

// 各类型的安全值（仅用于核对 safe_response fixture 的结构）：noul=0、choice=calm、score=等级 0。
var goldenSafe = map[string]domain.StandardValue{
	"noul":   {Kind: domain.KindBinary, Probability: 0},
	"choice": {Kind: domain.KindCategorical, Selected: "calm"},
	"score":  {Kind: domain.KindOrdinal, Level: 0},
}

type safeByType struct{}

func (safeByType) SafeValue(_ domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	v, ok := goldenSafe[q.SourceType]
	return v, ok
}

// 黄金测试：每个 verified 的 response fixture 经组装器往返后与原 JSON 语义相等
// （类型、键名、值域），不承诺字节级一致。
func TestGolden_ResponseFixturesRoundTrip(t *testing.T) {
	fixtures := verifiedFixtures(t)
	var checked int
	for _, typ := range []string{"noul", "choice", "score"} {
		reqFx, respFx := fixtures[typ][fixture.KindRequest], fixtures[typ][fixture.KindResponse]
		require.NotEmpty(t, reqFx.ID, typ)
		require.NotEmpty(t, respFx.ID, typ)

		t.Run(respFx.ID, func(t *testing.T) {
			a := newAdapter()
			req := mustParse(t, reqFx.Body)
			require.False(t, req.Passthrough, "request fixture 必须是可短路候选")
			assert.Equal(t, typ, req.Questions[0].SourceType)

			// 1. 直接组装（未注入）：语义相等。
			out, err := a.Assemble(req, respFx.Body, nil)
			require.NoError(t, err)
			assert.JSONEq(t, string(respFx.Body), string(out))

			// 2. 注入后再组装：上游多出注入题答案，组装后剥离，仍与原响应语义相等。
			inj, err := a.Inject(req, injectSpecs)
			require.NoError(t, err)
			withInjected := addInjectedAnswers(t, a, inj, respFx.Body)
			out, err = a.Assemble(inj, withInjected, nil)
			require.NoError(t, err)
			assert.JSONEq(t, string(respFx.Body), string(out))

			// 3. 值域：每个答案都能映射到标准层（类型、取值范围、键集合与请求一致）。
			ua, err := a.ParseUpstream(req, respFx.Body)
			require.NoError(t, err)
			require.NotEmpty(t, ua.Caller)
			for _, ans := range ua.Caller {
				res, err := a.ToStandard(req, req.Questions[ans.Index], ans)
				require.NoError(t, err)
				assert.Equal(t, typ, res.SourceQuestionType)
			}
			checked++
		})
	}
	assert.Equal(t, 3, checked)
}

// addInjectedAnswers 把注入题的答案追加进上游响应。
func addInjectedAnswers(t *testing.T, a adapter.ProtocolAdapter, inj *domain.ParsedRequest, resp []byte) []byte {
	t.Helper()
	var env map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(resp, &env))
	var answers map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(env["answers"], &answers))
	for _, q := range inj.Questions {
		if !q.Injected {
			continue
		}
		v := domain.StandardValue{Kind: q.Kind}
		switch q.Kind {
		case domain.KindCategorical:
			v.Selected = "calm"
		case domain.KindOrdinal:
			v.Level = 1
		}
		ans, err := a.Render(inj, q, v)
		require.NoError(t, err)
		answers[q.ID] = ans.Raw
	}
	var err error
	env["answers"], err = json.Marshal(answers)
	require.NoError(t, err)
	out, err := json.Marshal(env)
	require.NoError(t, err)
	return out
}

// safe_response fixture 描述的结构必须与插件实际生成的安全响应语义相等。
func TestGolden_SafeResponseFixturesMatchGenerator(t *testing.T) {
	fixtures := verifiedFixtures(t)
	for _, typ := range []string{"noul", "choice", "score"} {
		reqFx, safeFx := fixtures[typ][fixture.KindRequest], fixtures[typ][fixture.KindSafeResponse]
		require.NotEmpty(t, safeFx.ID, typ)

		t.Run(safeFx.ID, func(t *testing.T) {
			a := newAdapter()
			req := mustParse(t, reqFx.Body)
			body, err := a.SafeResponse(req, safeByType{}, fixture.LevelDocDerived)
			require.NoError(t, err)
			assert.JSONEq(t, string(safeFx.Body), string(body))

			// usage 为零值。
			var env struct {
				Usage map[string]int `json:"usage"`
			}
			require.NoError(t, json.Unmarshal(body, &env))
			assert.Equal(t, map[string]int{"input_tokens": 0, "output_tokens": 0}, env.Usage)
		})
	}
}

// 值域独立核对：直接读取 fixture 的原始 JSON，而不经过插件代码，防止插件与 fixture 同步出错。
func TestGolden_ValueDomains(t *testing.T) {
	fixtures := verifiedFixtures(t)

	answerOf := func(f fixture.Fixture) map[string]any {
		var doc struct {
			Answers map[string]map[string]any `json:"answers"`
		}
		require.NoError(t, json.Unmarshal(f.Body, &doc), f.ID)
		require.Len(t, doc.Answers, 1, f.ID)
		for _, a := range doc.Answers {
			return a
		}
		return nil
	}

	for _, kind := range []fixture.Kind{fixture.KindResponse, fixture.KindSafeResponse} {
		t.Run("noul/"+string(kind), func(t *testing.T) {
			a := answerOf(fixtures["noul"][kind])
			assert.Equal(t, "noul", a["type"])
			p, ok := a["noul"].(float64)
			require.True(t, ok, "noul 必须是数字")
			assert.True(t, p >= 0 && p <= 1)
		})
		t.Run("choice/"+string(kind), func(t *testing.T) {
			a := answerOf(fixtures["choice"][kind])
			assert.Equal(t, "choice", a["type"])
			probs, ok := a["probabilities"].(map[string]any)
			require.True(t, ok, "choice 的 probabilities 必须是对象")
			assert.Contains(t, probs, a["choice"])
			for k, v := range probs {
				p, ok := v.(float64)
				require.True(t, ok, k)
				assert.True(t, p >= 0 && p <= 1, k)
			}
		})
		t.Run("score/"+string(kind), func(t *testing.T) {
			a := answerOf(fixtures["score"][kind])
			assert.Equal(t, "score", a["type"])
			probs, ok := a["probabilities"].(map[string]any)
			require.True(t, ok, "score 的 probabilities 必须是对象")
			legend, ok := a["legend"].(map[string]any)
			require.True(t, ok, "score 的 legend 必须是对象")
			require.Equal(t, len(legend), len(probs))
			for i := 0; i < len(legend); i++ { // 键为字符串索引 "0".."n-1"，两者同键
				key := strconv.Itoa(i)
				assert.Contains(t, probs, key)
				assert.Contains(t, legend, key)
			}
			s, ok := a["score"].(float64)
			require.True(t, ok)
			assert.True(t, s >= 0 && s <= float64(len(legend)-1))
		})
	}

	// 响应 fixture 的 score 是概率加权期望（独立计算，与 OpenAPI 示例的 1.7 对照）。
	a := answerOf(fixtures["score"][fixture.KindResponse])
	var expected float64
	for k, v := range a["probabilities"].(map[string]any) {
		i, err := strconv.Atoi(k)
		require.NoError(t, err)
		expected += float64(i) * v.(float64)
	}
	assert.InDelta(t, 1.7, expected, 1e-9)
	assert.InDelta(t, expected, a["score"].(float64), 1e-9)
}
