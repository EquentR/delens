//go:build integration

package audit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store/storetest"
)

const sentinel = "SENTINEL-RAW-7f3a"

type auditRow struct {
	CreatedAt       time.Time
	TraceID         string
	Protocol        string
	RouteState      string
	RouteReason     string
	MatchedRuleIDs  string
	CategoryCodes   string
	QuestionResults string
	UpstreamModel   string
	LatencyMS       int
	Fallback        bool
	APIKeyID        *int64
	APIKeyName      string
	RetentionTier   string
}

func TestGormSink_落库列值与事件字段一致(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	sink := audit.NewGormSink(s.DB)

	p, lvl, opt := 0.25, 3, 1
	keyID := int64(42)
	full := audit.Event{
		CreatedAt:      time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		TraceID:        "trace-full",
		Protocol:       domain.ProtocolDecisions,
		RouteState:     domain.RouteHitUpstream,
		RouteReason:    domain.ReasonInjectionSkipped,
		MatchedRuleIDs: []string{"rule-1", `we"ird,\id`},
		CategoryCodes:  []string{"fraud", "abuse"},
		QuestionResults: []audit.QuestionResult{
			{Code: "fraud", Kind: domain.KindBinary, SourceType: "predicate", Probability: &p, Triggered: true},
			{Code: "grade", Kind: domain.KindOrdinal, SourceType: "score", Level: &lvl, Degraded: true},
			{Code: "cat", Kind: domain.KindCategorical, SourceType: "choice", OptionIndex: &opt},
		},
		UpstreamModel: "model-x",
		LatencyMS:     321,
		Fallback:      true,
		APIKeyID:      &keyID,
		APIKeyName:    "风控主Key",
		RetentionTier: audit.TierLong,
	}
	empty := audit.Event{
		CreatedAt: time.Date(2026, 3, 4, 5, 6, 8, 0, time.UTC), TraceID: "trace-empty",
		Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort,
	}

	require.NoError(t, sink.WriteBatch(context.Background(), []audit.Event{full, empty}))

	load := func(trace string) auditRow {
		var r auditRow
		require.NoError(t, s.DB.Raw(`
			SELECT created_at, trace_id, protocol, route_state, route_reason,
			       matched_rule_ids::text AS matched_rule_ids, category_codes::text AS category_codes,
			       question_results::text AS question_results, upstream_model, latency_ms, fallback,
			       api_key_id, api_key_name, retention_tier
			FROM audit_events WHERE trace_id = ?`, trace).Scan(&r).Error)
		return r
	}

	r := load("trace-full")
	assert.True(t, full.CreatedAt.Equal(r.CreatedAt))
	assert.Equal(t, "decisions", r.Protocol)
	assert.Equal(t, "HIT_UPSTREAM", r.RouteState)
	assert.Equal(t, "INJECTION_SKIPPED", r.RouteReason)
	assert.Equal(t, `{rule-1,"we\"ird,\\id"}`, r.MatchedRuleIDs)
	assert.Equal(t, `{fraud,abuse}`, r.CategoryCodes)
	assert.Equal(t, "model-x", r.UpstreamModel)
	assert.Equal(t, 321, r.LatencyMS)
	assert.True(t, r.Fallback)
	require.NotNil(t, r.APIKeyID)
	assert.Equal(t, int64(42), *r.APIKeyID)
	assert.Equal(t, "风控主Key", r.APIKeyName)
	assert.Equal(t, "long", r.RetentionTier)

	var qr []audit.QuestionResult
	require.NoError(t, json.Unmarshal([]byte(r.QuestionResults), &qr))
	assert.Equal(t, full.QuestionResults, qr)

	e := load("trace-empty")
	assert.Equal(t, "{}", e.MatchedRuleIDs, "nil 切片落为空数组而非 NULL")
	assert.Equal(t, "{}", e.CategoryCodes)
	assert.JSONEq(t, "[]", e.QuestionResults)
	assert.Equal(t, "", e.RouteReason)
	assert.Equal(t, "short", e.RetentionTier)
}

func TestGormSink_哨兵字符串不出现在任何列(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	w := audit.NewWriter(audit.NewGormSink(s.DB), audit.Config{BatchSize: 1}, audit.Options{})

	// 模拟调用方把原文误塞进追踪 ID：Normalize 会丢弃；其余字段为枚举/配置值，不含原文。
	w.Emit(audit.Event{
		TraceID: sentinel + " 原文", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteHitUpstream,
		MatchedRuleIDs: []string{"r1"}, CategoryCodes: []string{"c1"},
	})
	w.Emit(audit.Event{TraceID: "ok-trace", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, w.Close(ctx))
	require.Equal(t, int64(2), w.Stats().Written)

	var hits int
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM audit_events a WHERE a::text LIKE ?`, "%"+sentinel+"%").Scan(&hits).Error)
	assert.Zero(t, hits, "哨兵字符串不得出现在审计表的任何列")

	var total int
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM audit_events`).Scan(&total).Error)
	assert.Equal(t, 2, total)
}

func TestWriter_端到端批量落库(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	w := audit.NewWriter(audit.NewGormSink(s.DB), audit.Config{BatchSize: 7, FlushInterval: 20 * time.Millisecond}, audit.Options{})
	for i := 0; i < 25; i++ {
		w.Emit(audit.Event{TraceID: fmt.Sprintf("t-%d", i), Protocol: domain.ProtocolDecisions, RouteState: domain.RouteMissSampledUpstream})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, w.Close(ctx))

	var n int
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM audit_events WHERE retention_tier = 'short'`).Scan(&n).Error)
	assert.Equal(t, 25, n)
}

func TestGormSink_空批次与违反约束的错误(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	sink := audit.NewGormSink(s.DB)
	require.NoError(t, sink.WriteBatch(context.Background(), nil))
	// 非法路由状态被表的 CHECK 约束拒绝，错误应返回而非 panic。
	err := sink.WriteBatch(context.Background(), []audit.Event{{TraceID: "x", RouteState: "BOGUS", RetentionTier: audit.TierShort}})
	assert.Error(t, err)
}
