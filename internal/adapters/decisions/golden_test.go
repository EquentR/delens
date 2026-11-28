package decisions_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

func verifiedByKind(t *testing.T, kind fixture.Kind) map[string]fixture.Fixture {
	t.Helper()
	set, err := decisions.Fixtures()
	require.NoError(t, err)
	byID := map[string]fixture.Fixture{}
	for _, f := range set.All() {
		if f.Status == fixture.StatusVerified && f.Kind == kind {
			byID[f.ID] = f
		}
	}
	require.NotEmpty(t, byID, "没有已验证的 %s fixture", kind)
	return byID
}

// valueDomain 中的 fixture 关联信息。
type domainInfo struct {
	RequestFixture string `json:"requestFixture"`
	SafeValues     []struct {
		Kind        string  `json:"kind"`
		Probability float64 `json:"probability"`
		Selected    any     `json:"selected"`
		Level       int     `json:"level"`
	} `json:"safeValues"`
}

func infoOf(t *testing.T, f fixture.Fixture) domainInfo {
	t.Helper()
	var info domainInfo
	require.NoError(t, json.Unmarshal(f.ValueDomain, &info), f.ID)
	require.NotEmpty(t, info.RequestFixture, "%s：valueDomain 必须指明对应的 request fixture", f.ID)
	return info
}

// 每个 verified 的 request fixture 都是可短路候选（不被判为透传），且问题类型与 fixture 一致。
func TestGolden_RequestFixturesParse(t *testing.T) {
	for id, f := range verifiedByKind(t, fixture.KindRequest) {
		t.Run(id, func(t *testing.T) {
			req := mustParse(t, f.Body)
			require.False(t, req.Passthrough, "原因 %s", req.PassthroughReason)
			require.NotEmpty(t, req.Questions)
			assert.Equal(t, f.QuestionType, req.Questions[0].SourceType)
		})
	}
}

// 黄金测试：每个 verified 的 response fixture 经组装器往返后与原 JSON 语义相等
// （类型、键名、值域），不承诺字节级一致。
func TestGolden_ResponseFixturesRoundTrip(t *testing.T) {
	requests := verifiedByKind(t, fixture.KindRequest)
	for id, resp := range verifiedByKind(t, fixture.KindResponse) {
		t.Run(id, func(t *testing.T) {
			a := newAdapter()
			reqFx, ok := requests[infoOf(t, resp).RequestFixture]
			require.True(t, ok, "request fixture 不存在或未验证")
			req := mustParse(t, reqFx.Body)
			require.False(t, req.Passthrough)

			// 1. 直接组装（未注入）：语义相等。
			out, err := a.Assemble(req, resp.Body, nil)
			require.NoError(t, err)
			assert.JSONEq(t, string(resp.Body), string(out))

			// 2. 注入后再组装：上游多出注入题答案，组装后剥离，仍与原响应语义相等。
			inj, err := a.Inject(req, injectSpecs)
			require.NoError(t, err)
			out, err = a.Assemble(inj, withInjectedAnswers(t, a, inj, resp.Body), nil)
			require.NoError(t, err)
			assert.JSONEq(t, string(resp.Body), string(out))

			// 3. 值域：每个非 refusal 答案都能映射到标准层。
			ua, err := a.ParseUpstream(req, resp.Body)
			require.NoError(t, err)
			require.NotEmpty(t, ua.Caller)
			for _, ans := range ua.Caller {
				res, err := a.ToStandard(req, req.Questions[ans.Index], ans)
				require.NoError(t, err)
				if res.Refusal != nil {
					continue
				}
				assert.Equal(t, resp.QuestionType, res.SourceQuestionType)
			}
		})
	}
}

// withInjectedAnswers 把注入题的答案追加进上游响应的 answers 数组。
func withInjectedAnswers(t *testing.T, a adapter.ProtocolAdapter, inj *domain.ParsedRequest, resp []byte) []byte {
	t.Helper()
	var env map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(resp, &env))
	var answers []json.RawMessage
	require.NoError(t, json.Unmarshal(env["answers"], &answers))
	for _, q := range inj.Questions {
		if !q.Injected {
			continue
		}
		v := domain.StandardValue{Kind: q.Kind}
		switch q.Kind {
		case domain.KindCategorical:
			v.Selected = "a"
		case domain.KindOrdinal:
			v.Level = 1
		}
		ans, err := a.Render(inj, q, v)
		require.NoError(t, err)
		answers = append(answers, ans.Raw)
	}
	var err error
	env["answers"], err = json.Marshal(answers)
	require.NoError(t, err)
	out, err := json.Marshal(env)
	require.NoError(t, err)
	return out
}

type fixtureSafe []struct {
	Kind        string  `json:"kind"`
	Probability float64 `json:"probability"`
	Selected    any     `json:"selected"`
	Level       int     `json:"level"`
}

func (s fixtureSafe) SafeValue(_ domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	if q.Index >= len(s) {
		return domain.StandardValue{}, false
	}
	v := s[q.Index]
	return domain.StandardValue{Kind: domain.QuestionKind(v.Kind), Probability: v.Probability, Selected: v.Selected, Level: v.Level}, true
}

// safe_response fixture 描述的结构必须与插件按其 valueDomain 中的安全值实际生成的响应语义相等。
func TestGolden_SafeResponseFixturesMatchGenerator(t *testing.T) {
	requests := verifiedByKind(t, fixture.KindRequest)
	for id, safeFx := range verifiedByKind(t, fixture.KindSafeResponse) {
		t.Run(id, func(t *testing.T) {
			info := infoOf(t, safeFx)
			reqFx, ok := requests[info.RequestFixture]
			require.True(t, ok)
			req := mustParse(t, reqFx.Body)

			body, err := newAdapter().SafeResponse(req, fixtureSafe(info.SafeValues), fixture.LevelDocDerived)
			require.NoError(t, err)
			assert.JSONEq(t, string(safeFx.Body), string(body))

			// usage 为零值，细项齐全。
			var env struct {
				Usage map[string]any `json:"usage"`
			}
			require.NoError(t, json.Unmarshal(body, &env))
			assert.Equal(t, map[string]any{
				"input_tokens": float64(0), "output_tokens": float64(0), "total_tokens": float64(0),
				"input_tokens_details":  map[string]any{"cached_tokens": float64(0), "cache_write_tokens": float64(0)},
				"output_tokens_details": map[string]any{"reasoning_tokens": float64(0)},
			}, env.Usage)
		})
	}
}

// 值域独立核对：直接读取 fixture 的原始 JSON，而不经过插件代码，防止插件与 fixture 同步出错。
func TestGolden_ValueDomains(t *testing.T) {
	check := func(t *testing.T, f fixture.Fixture) {
		var doc struct {
			Answers []map[string]any `json:"answers"`
			Usage   map[string]any   `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(f.Body, &doc))
		require.NotEmpty(t, doc.Answers)
		for _, usageKey := range []string{"input_tokens", "output_tokens", "total_tokens"} {
			assert.Contains(t, doc.Usage, usageKey)
		}
		for _, a := range doc.Answers {
			switch a["type"] {
			case "refusal":
				assert.Contains(t, a, "name")
				assert.NotContains(t, a, "probability")
			case "predicate":
				p, ok := a["probability"].(float64)
				require.True(t, ok)
				assert.True(t, p >= 0 && p <= 1)
				assert.NotContains(t, a, "confidence", "I-02：predicate 答案无 confidence")
			case "choice":
				probs, ok := a["probabilities"].([]any)
				require.True(t, ok, "choice 的 probabilities 必须是数组")
				found := false
				for _, p := range probs {
					pm := p.(map[string]any)
					pv := pm["probability"].(float64)
					assert.True(t, pv >= 0 && pv <= 1)
					if pm["value"] == a["choice"] { // string 与 bool 是不同类型，interface 比较恰好区分
						found = true
					}
				}
				assert.True(t, found, "choice 必须是 probabilities 中的某个值")
				_, ok = a["confidence"].(float64)
				assert.True(t, ok)
			case "score":
				probs, ok := a["probabilities"].([]any)
				require.True(t, ok)
				var expected float64
				for i, p := range probs {
					pm := p.(map[string]any)
					assert.Equal(t, float64(i), pm["value"], "等级索引从 0 开始")
					assert.IsType(t, "", pm["label"])
					expected += float64(i) * pm["probability"].(float64)
				}
				// score 是概率加权的等级索引期望，可落在两个等级之间。
				assert.InDelta(t, expected, a["score"].(float64), 1e-9)
				_, ok = a["confidence"].(float64)
				assert.True(t, ok)
			default:
				t.Fatalf("未知答案类型 %v", a["type"])
			}
		}
	}
	for _, kind := range []fixture.Kind{fixture.KindResponse, fixture.KindSafeResponse} {
		for id, f := range verifiedByKind(t, kind) {
			t.Run(id, func(t *testing.T) { check(t, f) })
		}
	}
}
