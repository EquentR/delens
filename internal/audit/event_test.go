package audit_test

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
)

func fullEvent() audit.Event {
	p := 0.9
	lvl := 2
	opt := 1
	keyID := int64(9)
	return audit.Event{
		CreatedAt:           time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		TraceID:             "trace-1",
		Protocol:            domain.ProtocolSystemOne,
		RouteState:          domain.RouteHitUpstream,
		RouteReason:         domain.ReasonInjectionSkipped,
		MatchedRuleIDs:      []string{"r1"},
		MatchedRulePatterns: []string{"转账"},
		CategoryCodes:       []string{"fraud"},
		QuestionResults: []audit.QuestionResult{{
			Code: "fraud", Kind: domain.KindBinary, SourceType: "noul",
			Probability: &p, Probabilities: []float64{0.1, 0.9}, Level: &lvl, OptionIndex: &opt,
			Triggered: true, Degraded: true,
		}},
		UpstreamModel: "m",
		LatencyMS:     12,
		Fallback:      true,
		APIKeyID:      &keyID,
		APIKeyName:    "风控业务A",
		RetentionTier: audit.TierLong,
	}
}

func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// 序列化白名单黄金测试：新增字段会使本测试失败，从而强制评审（G4）。
func TestEvent_序列化键集合固定(t *testing.T) {
	assert.Equal(t, []string{
		"api_key_id", "api_key_name", "caller_questions_forwarded", "caller_questions_replaced", "caller_questions_synthesized",
		"category_codes", "created_at", "fallback", "latency_ms", "matched_rule_ids", "matched_rule_patterns",
		"protocol", "question_results", "retention_tier", "route_reason", "route_state",
		"trace_id", "upstream_model",
	}, jsonKeys(t, fullEvent()))

	assert.Equal(t, []string{
		"code", "degraded", "kind", "level", "option_index", "probabilities", "probability", "source_type", "triggered",
	}, jsonKeys(t, fullEvent().QuestionResults[0]))
}

// 事件类型树中不得出现 map、interface、指针以外的动态类型，杜绝携带任意内容。
func TestEvent_类型树不含自由形态字段(t *testing.T) {
	var walk func(path string, ty reflect.Type)
	walk = func(path string, ty reflect.Type) {
		switch ty.Kind() {
		case reflect.Map, reflect.Interface, reflect.Func, reflect.Chan, reflect.UnsafePointer, reflect.Array:
			t.Errorf("%s 的类型 %s 属于自由形态/动态类型", path, ty)
		case reflect.Pointer, reflect.Slice:
			walk(path+"[]", ty.Elem())
		case reflect.Struct:
			if ty == reflect.TypeOf(time.Time{}) {
				return
			}
			for i := 0; i < ty.NumField(); i++ {
				f := ty.Field(i)
				walk(path+"."+f.Name, f.Type)
			}
		}
	}
	walk("Event", reflect.TypeOf(audit.Event{}))
}

func TestDeriveTier(t *testing.T) {
	triggered := []audit.QuestionResult{{Code: "c", Triggered: true}}
	untriggered := []audit.QuestionResult{{Code: "c"}}
	cases := []struct {
		name string
		ev   audit.Event
		want audit.Tier
	}{
		{"规则命中", audit.Event{RouteState: domain.RouteHitUpstream}, audit.TierLong},
		{"命中且未触发仍为长期", audit.Event{RouteState: domain.RouteHitUpstream, QuestionResults: untriggered}, audit.TierLong},
		{"盲测采样", audit.Event{RouteState: domain.RouteMissSampledUpstream}, audit.TierShort},
		{"盲测采样但分类触发（拦截）", audit.Event{RouteState: domain.RouteMissSampledUpstream, QuestionResults: triggered}, audit.TierLong},
		{"盲测采样且分类被跳过", audit.Event{RouteState: domain.RouteMissSampledUpstream, RouteReason: domain.ReasonInjectionSkipped}, audit.TierLong},
		{"普通放行（短路）", audit.Event{RouteState: domain.RouteMissBypass}, audit.TierShort},
		{"普通放行（短路）但分类触发", audit.Event{RouteState: domain.RouteMissBypass, QuestionResults: triggered}, audit.TierLong},
		{"普通转发", audit.Event{RouteState: domain.RouteMissForward, RouteReason: domain.ReasonUnknownQuestionType}, audit.TierShort},
		{"降级状态", audit.Event{RouteState: domain.RouteUpstreamFallback}, audit.TierLong},
		{"降级标志", audit.Event{RouteState: domain.RouteMissSampledUpstream, Fallback: true}, audit.TierLong},
		{"分类结果降级", audit.Event{RouteState: domain.RouteMissSampledUpstream, QuestionResults: []audit.QuestionResult{{Code: "c", Degraded: true}}}, audit.TierLong},
		{"覆盖调用方给定的层级", audit.Event{RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierShort}, audit.TierLong},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, audit.DeriveTier(tc.ev))
		})
	}
}

func TestEvent_Normalize_推导层级并剔除非法追踪ID(t *testing.T) {
	ev := audit.Event{RouteState: domain.RouteHitUpstream, TraceID: "SENTINEL RAW with space\n"}
	got := ev.Normalize(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, audit.TierLong, got.RetentionTier)
	assert.Empty(t, got.TraceID, "不合法的追踪 ID 可能夹带原文，必须丢弃")
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), got.CreatedAt)

	ev = audit.Event{RouteState: domain.RouteMissBypass, TraceID: "abc-1", CreatedAt: time.Unix(1, 0).UTC()}
	got = ev.Normalize(time.Now())
	assert.Equal(t, "abc-1", got.TraceID)
	assert.Equal(t, time.Unix(1, 0).UTC(), got.CreatedAt, "已有时间不被覆盖")
	assert.Equal(t, audit.TierShort, got.RetentionTier)
}
