package systemone_test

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
	top, topValues := objectEntries(t, req.Raw)
	var qRaw json.RawMessage
	for i, k := range top {
		if k == "questions" {
			qRaw = topValues[i]
		}
	}
	ids, defs := objectEntries(t, qRaw)

	answers := map[string]json.RawMessage{}
	for i, q := range req.Questions {
		require.Equal(t, ids[i], q.ID)
		var def struct {
			Criteria json.RawMessage `json:"criteria"`
		}
		require.NoError(t, json.Unmarshal(defs[i], &def))

		var v domain.StandardValue
		switch q.Kind {
		case domain.KindBinary:
			v = domain.StandardValue{Kind: q.Kind, Probability: 0.25 + 0.01*float64(i)}
		case domain.KindCategorical:
			opts, _ := objectEntries(t, def.Criteria)
			v = domain.StandardValue{Kind: q.Kind, Selected: opts[len(opts)-1]}
		case domain.KindOrdinal:
			var levels []json.RawMessage
			require.NoError(t, json.Unmarshal(def.Criteria, &levels))
			v = domain.StandardValue{Kind: q.Kind, Level: len(levels) - 1}
		}
		ans, err := a.Render(req, q, v)
		require.NoError(t, err)
		answers[q.ID] = ans.Raw
	}
	body, err := json.Marshal(map[string]any{
		"model":   req.Model,
		"answers": answers,
		"usage":   map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	require.NoError(t, err)
	return body
}

// systemOneCases 是一致性套件使用的 System One 输入。
func systemOneCases(t testing.TB) adaptertest.Cases {
	return adaptertest.Cases{
		ValidRequest:          mixedBody,
		UnknownTypeRequest:    request(`"s"`, `{"q":{"type":"exotic","instructions":"x"}}`),
		InvalidJSON:           []byte(`{not json`),
		PassthroughRequest:    request(`"s"`, `{"q":`+qNoul+`}`, `"stream":true`),
		PassthroughReason:     domain.ReasonUnsupportedFeature,
		ReservedPrefixRequest: request(`"s"`, `{"__delens_x":`+qNoul+`}`),
		BypassableRequest:     mixedBody,
		SafeValues:            mixedSafe,
		UpstreamResponse:      func(req *domain.ParsedRequest) []byte { return upstreamFor(t, req) },
	}
}

// 插件必须通过全部一致性检查，且每个检查项都被执行（套件不能空转）。
func TestAdapterConformance(t *testing.T) {
	report := adaptertest.CheckReport(newAdapter(), systemOneCases(t))
	require.Empty(t, report.Failures, "一致性套件失败：%v", report.Failures)
	require.ElementsMatch(t, adaptertest.AllChecks(), report.Executed)
}

func TestAdapterConformance_Run(t *testing.T) {
	adaptertest.Run(t, newAdapter(), systemOneCases(t))
}
