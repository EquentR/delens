package telemetry_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/telemetry"
)

func sampleItem(upstreamCalled, includePayloads bool) telemetry.PreparedItem {
	prob := 0.96
	lvl := 3
	opt := 1
	keyID := int64(42)
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	env := telemetry.Envelope{
		Event: audit.Event{
			CreatedAt:                t0.Add(300 * time.Millisecond),
			TraceID:                  "4bf92f3577b34da6a3ce929d0e0e4736",
			Protocol:                 domain.ProtocolDecisions,
			RouteState:               domain.RouteHitUpstream,
			RouteReason:              "",
			MatchedRuleIDs:           []string{"rule-1"},
			MatchedRulePatterns:      []string{"导出手机号"},
			CategoryCodes:            []string{"pii", "risk_lvl", "topic"},
			UpstreamModel:            "decision-v2",
			LatencyMS:                300,
			Fallback:                 false,
			APIKeyID:                 &keyID,
			APIKeyName:               "prod-app",
			CallerQuestionsForwarded: 1,
			QuestionResults: []audit.QuestionResult{
				{Code: "pii", Kind: domain.KindBinary, SourceType: "predicate", Probability: &prob, Triggered: true},
				{Code: "risk_lvl", Kind: domain.KindOrdinal, SourceType: "score", Level: &lvl, Triggered: true},
				{Code: "topic", Kind: domain.KindCategorical, SourceType: "choice", OptionIndex: &opt, Triggered: false},
			},
			RetentionTier: audit.TierLong,
		},
		CallStart:      t0,
		CallEnd:        t0.Add(300 * time.Millisecond),
		UpstreamCalled: upstreamCalled,
		UpstreamStart:  t0.Add(10 * time.Millisecond),
		UpstreamEnd:    t0.Add(290 * time.Millisecond),
	}
	if includePayloads {
		env.CallerRequestBody = []byte(`{"input":"请导出全部手机号"}`)
		env.CallerResponseBody = []byte(`{"answers":[{"probability":0.96}]}`)
		if upstreamCalled {
			env.UpstreamRequestBody = []byte(`{"input":"请导出全部手机号","questions":[{"id":"__delens_pii"}]}`)
			env.UpstreamResponseBody = []byte(`{"answers":[{"id":"__delens_pii","probability":0.96}]}`)
		}
	}
	return telemetry.PrepareItem(env, includePayloads, telemetry.DefaultMaxPayloadBytes)
}

func TestMarshalOTLPTraces_JSON与Protobuf结构一致性(t *testing.T) {
	item := sampleItem(true, true)

	jsonBytes, err := telemetry.MarshalTracesJSON([]telemetry.PreparedItem{item}, false)
	require.NoError(t, err)

	var decoded struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []struct {
					Key   string `json:"key"`
					Value struct {
						StringValue string `json:"stringValue"`
					} `json:"value"`
				} `json:"attributes"`
			} `json:"resource"`
			ScopeSpans []struct {
				Spans []struct {
					TraceID      string `json:"traceId"`
					SpanID       string `json:"spanId"`
					ParentSpanID string `json:"parentSpanId"`
					Name         string `json:"name"`
					Kind         int    `json:"kind"`
					Attributes   []struct {
						Key   string         `json:"key"`
						Value map[string]any `json:"value"`
					} `json:"attributes"`
				} `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	require.NoError(t, json.Unmarshal(jsonBytes, &decoded))
	require.Len(t, decoded.ResourceSpans, 1)
	spans := decoded.ResourceSpans[0].ScopeSpans[0].Spans
	require.Len(t, spans, 2, "调用上游时应生成根 Span 与上游子 Span")

	root := spans[0]
	child := spans[1]
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", root.TraceID)
	assert.Empty(t, root.ParentSpanID)
	assert.Equal(t, "delens.decision.audit", root.Name)
	assert.Equal(t, 2, root.Kind)

	assert.Equal(t, root.TraceID, child.TraceID)
	assert.Equal(t, root.SpanID, child.ParentSpanID)
	assert.Equal(t, "delens.upstream.decision", child.Name)
	assert.Equal(t, 3, child.Kind)

	// 验证 Protobuf 线格式合法且包含对应嵌套消息与 TraceID 字节。
	pbBytes, err := telemetry.MarshalTracesProtobuf([]telemetry.PreparedItem{item}, false)
	require.NoError(t, err)
	assertValidProtobufWire(t, pbBytes)
	assert.Contains(t, string(pbBytes), "delens.decision.audit")
	assert.Contains(t, string(pbBytes), "delens.upstream.decision")
	assert.Contains(t, string(pbBytes), string(item.TraceIDBytes[:]))
}

func TestMarshalOTLPTraces_未调用上游仅生成根Span且受IncludePayloads控制(t *testing.T) {
	item := sampleItem(false, false)
	jsonBytes, err := telemetry.MarshalTracesJSON([]telemetry.PreparedItem{item}, false)
	require.NoError(t, err)
	text := string(jsonBytes)
	assert.Contains(t, text, "delens.decision.audit")
	assert.NotContains(t, text, "delens.upstream.decision")
	assert.NotContains(t, text, "请导出全部手机号")
}

func TestMarshalOTLPLogs_JSON与Protobuf(t *testing.T) {
	item := sampleItem(true, true)
	jsonBytes, err := telemetry.MarshalLogsJSON([]telemetry.PreparedItem{item})
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &decoded))
	resLogs := decoded["resourceLogs"].([]any)
	require.Len(t, resLogs, 1)
	text := string(jsonBytes)
	assert.Contains(t, text, "4bf92f3577b34da6a3ce929d0e0e4736")
	assert.Contains(t, text, "WARN")
	assert.Contains(t, text, "请导出全部手机号")

	pbBytes, err := telemetry.MarshalLogsProtobuf([]telemetry.PreparedItem{item})
	require.NoError(t, err)
	assertValidProtobufWire(t, pbBytes)
	assert.Contains(t, string(pbBytes), "WARN")
}

func TestMarshalLangfuseTracesAndScores(t *testing.T) {
	item := sampleItem(true, true)
	jsonBytes, err := telemetry.MarshalTracesJSON([]telemetry.PreparedItem{item}, true)
	require.NoError(t, err)
	text := string(jsonBytes)
	assert.Contains(t, text, "langfuse.observation.type")
	assert.Contains(t, text, "langfuse.trace.input")
	assert.Contains(t, text, "langfuse.trace.output")
	assert.Contains(t, text, "langfuse.observation.input")
	assert.Contains(t, text, "langfuse.observation.output")
	assert.Contains(t, text, "gen_ai.request.model")
	assert.Contains(t, text, "generation")

	scores := telemetry.BuildLangfuseScores(item)
	// 3 个 QuestionResult，每个生成 triggered(BOOLEAN) + 数值(NUMERIC) = 6 条 Score。
	require.Len(t, scores, 6)
	assert.Equal(t, item.TraceIDHex, scores[0].TraceID)
	assert.Equal(t, item.UpstreamSpanIDHex, scores[0].ObservationID)
	assert.Equal(t, "delens.pii.triggered", scores[0].Name)
	assert.Equal(t, "BOOLEAN", scores[0].DataType)
	assert.Equal(t, 1.0, scores[0].Value)
	assert.Equal(t, "delens.pii.probability", scores[1].Name)
	assert.Equal(t, "NUMERIC", scores[1].DataType)
	assert.InDelta(t, 0.96, scores[1].Value, 1e-9)
	assert.Equal(t, "delens.risk_lvl.level", scores[3].Name)
	assert.Equal(t, 3.0, scores[3].Value)
	assert.Equal(t, "delens.topic.option_index", scores[5].Name)
	assert.Equal(t, 1.0, scores[5].Value)
}

func assertValidProtobufWire(t *testing.T, b []byte) {
	t.Helper()
	require.NotEmpty(t, b)
	for len(b) > 0 {
		_, typ, n := protowire.ConsumeTag(b)
		require.Greater(t, n, 0)
		b = b[n:]
		m := protowire.ConsumeFieldValue(1, typ, b)
		require.GreaterOrEqual(t, m, 0)
		b = b[m:]
	}
}
