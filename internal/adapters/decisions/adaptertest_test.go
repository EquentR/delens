package decisions_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter/adaptertest"
	"github.com/EquentR/delens/internal/domain"
)

// upstreamFor 为（已注入的）请求构造上游响应：每题一个答案，调用方答案之间互不相同。
func upstreamFor(t testing.TB, req *domain.ParsedRequest) []byte {
	a := newAdapter()
	var env struct {
		Questions []struct {
			Choices []struct {
				Value any `json:"value"`
			} `json:"choices"`
			Levels []json.RawMessage `json:"levels"`
		} `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(req.Raw, &env))
	require.Len(t, env.Questions, len(req.Questions))

	answers := make([]json.RawMessage, 0, len(req.Questions))
	for i, q := range req.Questions {
		var v domain.StandardValue
		switch q.Kind {
		case domain.KindBinary:
			v = domain.StandardValue{Kind: q.Kind, Probability: 0.25 + 0.01*float64(i)}
		case domain.KindCategorical:
			c := env.Questions[i].Choices
			v = domain.StandardValue{Kind: q.Kind, Selected: c[len(c)-1].Value}
		case domain.KindOrdinal:
			v = domain.StandardValue{Kind: q.Kind, Level: len(env.Questions[i].Levels) - 1}
		}
		ans, err := a.Render(req, q, v)
		require.NoError(t, err)
		answers = append(answers, ans.Raw)
	}
	out, err := json.Marshal(map[string]any{
		"model":   req.Model,
		"answers": answers,
		"usage":   json.RawMessage(usageFull),
	})
	require.NoError(t, err)
	return out
}

func decisionsCases(t testing.TB) adaptertest.Cases {
	return adaptertest.Cases{
		ValidRequest:          mixedBody,
		UnknownTypeRequest:    body(`"x"`, `[{"type":"exotic","instructions":"x"}]`),
		InvalidJSON:           []byte(`{not json`),
		PassthroughRequest:    body(`"x"`, `[`+qPredicate+`]`, `"stream":true`),
		PassthroughReason:     domain.ReasonUnsupportedFeature,
		ReservedPrefixRequest: body(`"x"`, `[{"type":"predicate","name":"__delens_x","instructions":"x"}]`),
		BypassableRequest:     mixedBody,
		SafeValues:            mixedSafeValues{skip: -1},
		UpstreamResponse:      func(req *domain.ParsedRequest) []byte { return upstreamFor(t, req) },
	}
}

// 插件必须通过全部一致性检查，且每个检查项都被执行（套件不能空转）。
func TestAdapterConformance(t *testing.T) {
	report := adaptertest.CheckReport(newAdapter(), decisionsCases(t))
	require.Empty(t, report.Failures, "一致性套件失败：%v", report.Failures)
	require.ElementsMatch(t, adaptertest.AllChecks(), report.Executed)
}

func TestAdapterConformance_Run(t *testing.T) {
	adaptertest.Run(t, newAdapter(), decisionsCases(t))
}
