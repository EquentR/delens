package custom_test

// 本文件是 internal/custom 的黄金与表驱动测试。
// 覆盖：无分类、单分类触发/未触发、多分类冲突回填（同一目标按优先级高者胜）、
// 预算截断、注入题缺失（open/close 降级）、malformed 答案（close 降级）、
// 注入命名空间目标拒绝、Decisions refusal 答案（close 降级）。
//
// TDD 顺序说明：
//   - 本文件在实现文件（custom.go）之前编写，所有用例在实现前均编译失败（红）；
//   - 以下用例专项用于变异验证：TestPlanRequest_BudgetBoundary（边界触发截断）、
//     TestResolveUpstream_BinaryTriggerBoundary（概率边界）、
//     TestResolveUpstream_MalformedClose（malformed 降级矩阵）。

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/snapshot"
)

// ─────────────────────────── 测试辅助 ─────────────────────────────

var (
	soAd = systemone.New(systemone.Deps{})
	dcAd = decisions.New(decisions.Deps{})
)

func floatPtr(f float64) *float64 { return &f }
func intPtr(i int) *int           { return &i }

// parseSOReq 解析 System One 请求体（trace id 固定为 "test-trace"）。
func parseSOReq(t *testing.T, body string) *domain.ParsedRequest {
	t.Helper()
	req, err := soAd.Parse([]byte(body), "test-trace")
	require.NoError(t, err)
	require.False(t, req.Passthrough, "预期请求非透传")
	return req
}

// parseDCReq 解析 Decisions 请求体。
func parseDCReq(t *testing.T, body string) *domain.ParsedRequest {
	t.Helper()
	req, err := dcAd.Parse([]byte(body), "test-trace")
	require.NoError(t, err)
	require.False(t, req.Passthrough, "预期请求非透传")
	return req
}

// buildSnap 用给定分类构建快照；校验失败即 FailNow。
func buildSnap(t *testing.T, cats []risk.Category) *snapshot.Snapshot {
	return buildSnapWithMode(t, cats, domain.InjectionModeAppend)
}

func buildSnapWithMode(t *testing.T, cats []risk.Category, mode domain.InjectionMode) *snapshot.Snapshot {
	t.Helper()
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{Categories: cats, InjectionMode: mode})
	require.False(t, res.Failed(), "快照构建失败：%v", res.RuleErrors)
	require.Empty(t, res.Categories.Excluded, "部分分类被排除：%v", res.Categories.Excluded)
	snap := h.Load()
	require.NotNil(t, snap)
	return snap
}

// makeBinaryCategory 构造一个合法的 binary 分类（测试用）。
func makeBinaryCategory(code, targetID string, minProb float64, priority int, degrade risk.DegradePolicy) risk.Category {
	return risk.Category{
		Code:     code,
		Name:     code + " 分类",
		Criteria: "判断是否属于 " + code,
		Enabled:  true,
		Inject:   true,
		Priority: priority,
		Degrade:  degrade,
		Kind:     domain.KindBinary,
		Question: risk.QuestionDef{},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(minProb)},
			Target:   risk.Selector{ID: targetID},
			HighRisk: risk.Value{Probability: floatPtr(0.95)},
			Safe:     risk.Value{Probability: floatPtr(0.05)},
		},
	}
}

// makeCategoricalCategory 构造一个合法的 categorical 分类（测试用）。
func makeCategoricalCategory(code, targetID string, priority int, degrade risk.DegradePolicy) risk.Category {
	return risk.Category{
		Code:     code,
		Name:     code + " 分类",
		Criteria: "判断属于哪个类别",
		Enabled:  true,
		Inject:   true,
		Priority: priority,
		Degrade:  degrade,
		Kind:     domain.KindCategorical,
		Question: risk.QuestionDef{
			Options: []risk.Option{
				{Value: "low", Description: "低风险"},
				{Value: "high", Description: "高风险"},
			},
		},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{Values: []any{"high"}},
			Target:   risk.Selector{ID: targetID},
			HighRisk: risk.Value{Selected: "high"},
			Safe:     risk.Value{Selected: "low"},
		},
	}
}

// unmarshalAny 解析 JSON 为 any，供语义比较。
func unmarshalAny(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(data, &v))
	return v
}

// ─────────────────────────── System One 测试 ──────────────────────

// System One 请求体（含一个 noul 题）。
const soReq1 = `{"model":"m","state":{"x":"hello"},"questions":{"q1":{"type":"noul"}}}`

// System One 请求体（含两个 noul 题，用于多分类冲突测试）。
const soReq2 = `{"model":"m","state":{"x":"hello"},"questions":{"q1":{"type":"noul"},"q2":{"type":"noul"}}}`

// makeSoUpstreamResp 构造 System One 上游响应：callerAnswers 是调用方问题的答案，
// injectedAnswers 是注入题的答案（key → {"type":"noul","noul":p}）。
func makeSoUpstreamResp(callerAnswers map[string]float64, injectedAnswers map[string]float64) []byte {
	answers := make(map[string]any, len(callerAnswers)+len(injectedAnswers))
	for k, p := range callerAnswers {
		answers[k] = map[string]any{"type": "noul", "noul": p}
	}
	for k, p := range injectedAnswers {
		answers[k] = map[string]any{"type": "noul", "noul": p}
	}
	body := map[string]any{
		"model":   "m",
		"answers": answers,
		"usage":   map[string]int{"input": 1, "output": 1},
	}
	b, _ := json.Marshal(body)
	return b
}

// TestPlanRequest_NoCategoriesReturnsEmptyPlan：无启用分类时返回空计划（Request 为 nil）。
func TestPlanRequest_NoCategoriesReturnsEmptyPlan(t *testing.T) {
	req := parseSOReq(t, soReq1)
	snap := buildSnap(t, nil)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request)
	assert.Empty(t, plan.Injected)
	assert.Empty(t, plan.Skipped)
}

// TestPlanRequest_SingleCategoryInjected：单个启用分类被注入。
func TestPlanRequest_SingleCategoryInjected(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request, "应生成注入后的请求")
	assert.Equal(t, []string{"fraud"}, plan.Injected)
	assert.Empty(t, plan.Skipped)

	// 验证注入后的请求体包含 __delens_fraud
	var injBody map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(plan.Request.Raw, &injBody))
	var questions map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(injBody["questions"], &questions))
	assert.Contains(t, questions, "__delens_fraud", "注入题 __delens_fraud 应在请求体中")
	assert.Contains(t, questions, "q1", "调用方题 q1 应保留")
}

// TestPlanRequest_Passthrough：透传请求返回 ErrPassthrough。
func TestPlanRequest_Passthrough(t *testing.T) {
	// 构造透传请求（含不支持特性）
	body := []byte(`{"model":"m","state":{},"questions":{"q1":{"type":"box","x":1}}}`)
	req, err := soAd.Parse(body, "test-trace")
	require.NoError(t, err)
	require.True(t, req.Passthrough, "预期请求为透传")

	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	_, err = custom.PlanRequest(soAd, req, snap)
	require.ErrorIs(t, err, adapter.ErrPassthrough)
}

// TestPlanRequest_BudgetBoundary：变异验证——预算截断精确边界。
// System One MaxQuestions=16；请求已有 15 题，budget=1；2 个分类时截断 1 个。
func TestPlanRequest_BudgetBoundary(t *testing.T) {
	// 构造含 15 个 noul 题的请求
	questions := make(map[string]any, 15)
	for i := 0; i < 15; i++ {
		qid := string([]byte{'a' + byte(i%26)}) + string([]byte{'0' + byte(i/26)})
		questions[qid] = map[string]string{"type": "noul"}
	}
	body, _ := json.Marshal(map[string]any{
		"model":     "m",
		"state":     map[string]string{"x": "hello"},
		"questions": questions,
	})
	req := parseSOReq(t, string(body))
	require.Len(t, req.Questions, 15, "预期 15 个调用方题")

	// 2 个分类，只能注入 1 个（MaxQuestions=16，剩余预算=1）
	cats := []risk.Category{
		makeBinaryCategory("fraud", "a0", 0.7, 20, risk.DegradeOpen), // 高优先级
		makeBinaryCategory("spam", "b0", 0.7, 10, risk.DegradeOpen),  // 低优先级
	}
	snap := buildSnap(t, cats)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Equal(t, []string{"fraud"}, plan.Injected, "高优先级分类应注入")
	assert.Equal(t, []string{"spam"}, plan.Skipped, "低优先级分类应跳过")
	require.NotNil(t, plan.Request)
	assert.Len(t, plan.Request.Questions, 16, "注入后应有 16 题（恰好撑满预算）")
}

// TestPlanRequest_AllSkipped：题数已满，所有分类被跳过。
func TestPlanRequest_AllSkipped(t *testing.T) {
	// 构造恰好 16 题（System One 最大值）
	questions := make(map[string]any, 16)
	for i := 0; i < 16; i++ {
		questions[string([]byte{'a' + byte(i)})] = map[string]string{"type": "noul"}
	}
	body, _ := json.Marshal(map[string]any{
		"model":     "m",
		"state":     map[string]string{"x": "hello"},
		"questions": questions,
	})
	req := parseSOReq(t, string(body))
	require.Len(t, req.Questions, 16)

	cat := makeBinaryCategory("fraud", "a", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request)
	assert.Empty(t, plan.Injected)
	assert.Equal(t, []string{"fraud"}, plan.Skipped)
}

// TestResolveUpstream_NoCategoriesBodyReturned：无分类注入时，响应体（经 Assemble）返回。
func TestResolveUpstream_NoCategoriesBodyReturned(t *testing.T) {
	req := parseSOReq(t, soReq1)
	snap := buildSnap(t, nil)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.3}, nil)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	assert.Empty(t, out.Results)
	// 响应体应含 q1 的原始答案
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_BinaryTriggered：binary 分类触发，目标问题答案被 HighRisk 覆盖。
func TestResolveUpstream_BinaryTriggered(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)

	// 注入题概率 0.9 >= 阈值 0.7 → 触发
	upstream := makeSoUpstreamResp(
		map[string]float64{"q1": 0.3},
		map[string]float64{"__delens_fraud": 0.9},
	)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	// 验证分类结果
	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.Equal(t, "fraud", qr.Code)
	assert.Equal(t, domain.KindBinary, qr.Kind)
	assert.True(t, qr.Triggered)
	assert.False(t, qr.Degraded)
	require.NotNil(t, qr.Probability)
	assert.InDelta(t, 0.9, *qr.Probability, 1e-9)

	// 验证响应体：q1 应被 HighRisk(0.95) 覆盖，__delens_fraud 应被剥离
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.95}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_BinaryTriggerBoundary：变异验证——边界概率精确判定。
// 阈值=0.7；0.7 触发、0.699 不触发（边界变异测试）。
func TestResolveUpstream_BinaryTriggerBoundary(t *testing.T) {
	tests := []struct {
		name        string
		prob        float64
		wantTrigged bool
	}{
		{"恰好等于阈值触发", 0.7, true},
		{"低于阈值不触发", 0.699, false},
		{"高于阈值触发", 0.9, true},
	}
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := parseSOReq(t, soReq1)
			snap := buildSnap(t, []risk.Category{cat})
			plan, err := custom.PlanRequest(soAd, req, snap)
			require.NoError(t, err)

			upstream := makeSoUpstreamResp(
				map[string]float64{"q1": 0.1},
				map[string]float64{"__delens_fraud": tc.prob},
			)
			out, err := custom.Resolve(soAd, req, plan, upstream)
			require.NoError(t, err)
			require.Len(t, out.Results, 1)
			assert.Equal(t, tc.wantTrigged, out.Results[0].Triggered, "prob=%v", tc.prob)
		})
	}
}

// TestResolveUpstream_BinaryNotTriggered：binary 分类未触发，调用方答案逐字不变。
func TestResolveUpstream_BinaryNotTriggered(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	// 注入题概率 0.3 < 阈值 0.7 → 未触发
	upstream := makeSoUpstreamResp(
		map[string]float64{"q1": 0.3},
		map[string]float64{"__delens_fraud": 0.3},
	)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.False(t, qr.Triggered)
	assert.False(t, qr.Degraded)

	// q1 保持原始答案 0.3，不被覆盖
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_MissingAnswerOpen：注入题缺失 + DegradeOpen → 未触发，调用方答案不变。
func TestResolveUpstream_MissingAnswerOpen(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	// 上游响应中没有 __delens_fraud
	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.3}, nil)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.False(t, qr.Triggered, "open 策略下缺失应视为未触发")
	assert.True(t, qr.Degraded)

	// q1 保持原始答案
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_MissingAnswerClose：注入题缺失 + DegradeClose → 触发，HighRisk 覆盖。
func TestResolveUpstream_MissingAnswerClose(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeClose)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	// 上游响应中没有 __delens_fraud
	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.3}, nil)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.True(t, qr.Triggered, "close 策略下缺失应视为触发")
	assert.True(t, qr.Degraded)

	// q1 被 HighRisk(0.95) 覆盖
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.95}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_MalformedClose：变异验证——malformed 答案 + DegradeClose → 触发。
func TestResolveUpstream_MalformedClose(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeClose)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	// 注入题答案格式错误（noul 超出 [0,1] 范围）
	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"q1":             map[string]any{"type": "noul", "noul": 0.3},
			"__delens_fraud": map[string]any{"type": "noul", "noul": 999}, // 非法概率
		},
		"usage": map[string]int{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.True(t, qr.Triggered, "malformed + close 应视为触发")
	assert.True(t, qr.Degraded)

	// q1 被 HighRisk(0.95) 覆盖
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.95}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_MalformedOpen：malformed 答案 + DegradeOpen → 未触发，调用方答案不变。
func TestResolveUpstream_MalformedOpen(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"q1":             map[string]any{"type": "noul", "noul": 0.3},
			"__delens_fraud": map[string]any{"type": "noul", "noul": 999},
		},
		"usage": map[string]int{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.False(t, qr.Triggered)
	assert.True(t, qr.Degraded)

	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_ConflictingBackfill：两个分类的 Target 均指向 q1，优先级高者胜。
func TestResolveUpstream_ConflictingBackfill(t *testing.T) {
	req := parseSOReq(t, soReq1)
	// fraudHigh（优先级 20）与 spamLow（优先级 10）均指向 q1
	cats := []risk.Category{
		makeBinaryCategory("fraudhigh", "q1", 0.7, 20, risk.DegradeOpen),
		makeBinaryCategory("spamlow", "q1", 0.7, 10, risk.DegradeOpen),
	}
	snap := buildSnap(t, cats)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)

	// 两个注入题均触发
	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"q1":                 map[string]any{"type": "noul", "noul": 0.1},
			"__delens_fraudhigh": map[string]any{"type": "noul", "noul": 0.9},
			"__delens_spamlow":   map[string]any{"type": "noul", "noul": 0.9},
		},
		"usage": map[string]int{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)

	// 两个分类均触发
	require.Len(t, out.Results, 2)
	for _, qr := range out.Results {
		assert.True(t, qr.Triggered, "分类 %s 应触发", qr.Code)
	}

	// q1 应被 fraudhigh（优先级更高）的 HighRisk 覆盖
	// fraudhigh 和 spamlow 都有 HighRisk=0.95，所以覆盖值相同；
	// 关键是不会出现错误，且 q1 只被覆盖一次。
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.95}},"usage":{"input":1,"output":1}}`,
		string(out.Body))

	// fraudhigh 应在结果中排在更前（按注入顺序）——优先级更高的先处理
	assert.Equal(t, "fraudhigh", out.Results[0].Code, "高优先级分类应排首位")
}

// TestResolveUpstream_InvalidTargetInjectedNS：回填目标为注入命名空间的分类。
// 注意：risk.BuildIndex 在构建索引时已对此做了验证并排除该分类（校验码 backfill_target_injected）。
// 因此此类配置在生产路径上永远不会进入注入计划；本测试验证该配置被排除后，
// PlanRequest 返回空计划，Resolve 直接返回上游响应（不注入、不覆盖）。
func TestResolveUpstream_InvalidTargetInjectedNS(t *testing.T) {
	req := parseSOReq(t, soReq1)
	// 目标指向注入命名空间（无效）——BuildIndex 会排除此分类
	cat := risk.Category{
		Code:     "fraud",
		Name:     "欺诈",
		Criteria: "判断是否欺诈",
		Enabled:  true,
		Priority: 10,
		Degrade:  risk.DegradeOpen,
		Kind:     domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.7)},
			Target:   risk.Selector{ID: "__delens_something"}, // 注入命名空间！
			HighRisk: risk.Value{Probability: floatPtr(0.95)},
			Safe:     risk.Value{Probability: floatPtr(0.05)},
		},
	}
	// buildSnap 允许有排除项（该分类会被排除）
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{Categories: []risk.Category{cat}})
	require.False(t, res.Failed())
	// 验证该分类被排除（BuildIndex 在配置阶段拦截了注入命名空间目标）
	require.NotEmpty(t, res.Categories.Excluded, "目标在注入命名空间的分类应在构建阶段被排除")
	snap := h.Load()
	require.NotNil(t, snap)

	// 由于分类被排除，快照中没有启用分类，PlanRequest 返回空计划
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request, "无分类可注入")

	// Resolve 直接返回上游响应（无注入、无覆盖）
	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.3}, nil)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	assert.Empty(t, out.Results)
	// q1 保持原始答案
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_InvalidTargetNotExist：ADR-0010 起，绑定了不存在目标题的分类在 PlanRequest 阶段自动过滤，不发往上游，也不计入 Skipped。
func TestResolveUpstream_InvalidTargetNotExist(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "nonexistent", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request, "原请求不含目标题，不应发往上游")
	assert.Empty(t, plan.Injected)
	assert.Empty(t, plan.Skipped, "请求无关跳过不计入 INJECTION_SKIPPED")

	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.3}, nil)
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	assert.Empty(t, out.Results)
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.3}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// TestResolveUpstream_MultipleCategories：多个分类，各自独立处理。
func TestResolveUpstream_MultipleCategories(t *testing.T) {
	req := parseSOReq(t, soReq2)
	cats := []risk.Category{
		makeBinaryCategory("fraud", "q1", 0.7, 20, risk.DegradeOpen), // 触发（0.9>=0.7）
		makeBinaryCategory("spam", "q2", 0.7, 10, risk.DegradeOpen),  // 未触发（0.3<0.7）
	}
	snap := buildSnap(t, cats)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)
	assert.Equal(t, []string{"fraud", "spam"}, plan.Injected)

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"q1":             map[string]any{"type": "noul", "noul": 0.1},
			"q2":             map[string]any{"type": "noul", "noul": 0.2},
			"__delens_fraud": map[string]any{"type": "noul", "noul": 0.9},
			"__delens_spam":  map[string]any{"type": "noul", "noul": 0.3},
		},
		"usage": map[string]int{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	require.Len(t, out.Results, 2)

	// fraud 触发 → q1 覆盖为 0.95
	var fraudResult, spamResult audit.QuestionResult
	for _, r := range out.Results {
		switch r.Code {
		case "fraud":
			fraudResult = r
		case "spam":
			spamResult = r
		}
	}
	assert.True(t, fraudResult.Triggered)
	assert.False(t, spamResult.Triggered)

	// q1 被 HighRisk 覆盖，q2 保持原始值
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.95},"q2":{"type":"noul","noul":0.2}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

// ─────────────────────────── Decisions 测试 ───────────────────────

const dcReq1 = `{"model":"m","input":"hello","questions":[{"type":"predicate","name":"q1","instructions":"Is it risky?"}]}`

// makeDCUpstreamResp 构造 Decisions 上游响应。
// callerAnswers 是调用方问题的答案（name → probability），
// injectedAnswers 是注入题的答案（name → probability）。
func makeDCUpstreamResp(callerAnswers map[string]float64, injectedAnswers map[string]float64) []byte {
	// Decisions 答案是有序数组，调用方在前，注入题在后
	var answers []any
	answers = append(answers, map[string]any{"type": "predicate", "name": "q1", "probability": callerAnswers["q1"]})
	for name, p := range injectedAnswers {
		answers = append(answers, map[string]any{"type": "predicate", "name": name, "probability": p})
	}
	body := map[string]any{
		"model":   "m",
		"answers": answers,
		"usage":   map[string]int{"input_tokens": 10, "output_tokens": 5},
	}
	b, _ := json.Marshal(body)
	return b
}

// TestPlanRequest_DecisionsSingleCategory：Decisions 协议单分类注入。
func TestPlanRequest_DecisionsSingleCategory(t *testing.T) {
	req := parseDCReq(t, dcReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)
	assert.Equal(t, []string{"fraud"}, plan.Injected)

	// 验证注入后的 questions 数组含注入题
	var injBody struct {
		Questions []map[string]any `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(plan.Request.Raw, &injBody))
	require.Len(t, injBody.Questions, 2)
	assert.Equal(t, "__delens_fraud", injBody.Questions[1]["name"])
}

// TestResolveUpstream_DecisionsTriggered：Decisions 协议 binary 触发。
func TestResolveUpstream_DecisionsTriggered(t *testing.T) {
	req := parseDCReq(t, dcReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)

	upstream := makeDCUpstreamResp(
		map[string]float64{"q1": 0.1},
		map[string]float64{"__delens_fraud": 0.9},
	)
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.True(t, qr.Triggered)
	assert.False(t, qr.Degraded)
	require.NotNil(t, qr.Probability)
	assert.InDelta(t, 0.9, *qr.Probability, 1e-9)

	// q1 被 HighRisk(0.95) 覆盖，__delens_fraud 被剥离
	var respBody struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &respBody))
	require.Len(t, respBody.Answers, 1, "注入题答案应被剥离")
	assert.Equal(t, "q1", respBody.Answers[0]["name"])
	assert.InDelta(t, 0.95, respBody.Answers[0]["probability"], 1e-9)
}

// TestResolveUpstream_DecisionsNotTriggered：Decisions 协议未触发，调用方答案不变。
func TestResolveUpstream_DecisionsNotTriggered(t *testing.T) {
	req := parseDCReq(t, dcReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)

	upstream := makeDCUpstreamResp(
		map[string]float64{"q1": 0.1},
		map[string]float64{"__delens_fraud": 0.3},
	)
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.False(t, qr.Triggered)

	var respBody struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &respBody))
	require.Len(t, respBody.Answers, 1)
	assert.Equal(t, "q1", respBody.Answers[0]["name"])
	// q1 答案保持 0.1（未覆盖）
	assert.InDelta(t, 0.1, respBody.Answers[0]["probability"], 1e-9)
}

// TestResolveUpstream_DecisionsRefusalClose：Decisions refusal 答案 + DegradeClose → 触发。
// OD-06：refusal 视为该分类降级，按策略处理。
func TestResolveUpstream_DecisionsRefusalClose(t *testing.T) {
	req := parseDCReq(t, dcReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeClose)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)

	// 注入题返回 refusal
	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": []any{
			map[string]any{"type": "predicate", "name": "q1", "probability": 0.1},
			map[string]any{"type": "refusal", "name": "__delens_fraud"},
		},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.True(t, qr.Triggered, "refusal + close 应视为触发")
	assert.True(t, qr.Degraded)

	// q1 被 HighRisk(0.95) 覆盖
	var respBody struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &respBody))
	require.Len(t, respBody.Answers, 1)
	assert.InDelta(t, 0.95, respBody.Answers[0]["probability"], 1e-9)
}

// TestResolveUpstream_DecisionsRefusalOpen：Decisions refusal 答案 + DegradeOpen → 未触发。
func TestResolveUpstream_DecisionsRefusalOpen(t *testing.T) {
	req := parseDCReq(t, dcReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": []any{
			map[string]any{"type": "predicate", "name": "q1", "probability": 0.1},
			map[string]any{"type": "refusal", "name": "__delens_fraud"},
		},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)

	require.Len(t, out.Results, 1)
	qr := out.Results[0]
	assert.False(t, qr.Triggered)
	assert.True(t, qr.Degraded)

	// q1 保持原始答案
	var respBody struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &respBody))
	require.Len(t, respBody.Answers, 1)
	assert.InDelta(t, 0.1, respBody.Answers[0]["probability"], 1e-9)
}

// TestPlanRequest_DisabledCategorySkipped：禁用的分类不注入。
func TestPlanRequest_DisabledCategorySkipped(t *testing.T) {
	req := parseSOReq(t, soReq1)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	cat.Enabled = false // 禁用
	snap := buildSnap(t, []risk.Category{cat})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request)
	assert.Empty(t, plan.Injected)
}

func TestPlanRequest_InjectFalseNotInjected(t *testing.T) {
	req := parseSOReq(t, soReq1)
	labelOnly := risk.Category{
		Code: "label_only", Name: "仅归类", Enabled: true, Inject: false,
		Degrade: risk.DegradeOpen, Kind: domain.KindBinary,
	}
	snap := buildSnap(t, []risk.Category{labelOnly})
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request)
	assert.Empty(t, plan.Injected)
	assert.Empty(t, plan.Skipped)
}

func TestResolve_AuditOnlyObservationCategory(t *testing.T) {
	req := parseSOReq(t, soReq1)
	obs := risk.Category{
		Code: "obs_only", Name: "观测分类", Criteria: "判断是否异常",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
		Kind: domain.KindBinary, Backfill: nil,
	}
	snap := buildSnapWithMode(t, []risk.Category{obs}, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)
	assert.Equal(t, []string{"obs_only"}, plan.Injected)
	assert.Empty(t, plan.ReplacedTargets, "纯审计观测分类不得触发原题替换")

	upstream := makeSoUpstreamResp(map[string]float64{"q1": 0.2}, map[string]float64{"__delens_obs_only": 0.91})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	require.Len(t, out.Results, 1)
	assert.Equal(t, "obs_only", out.Results[0].Code)
	assert.False(t, out.Results[0].Triggered, "纯审计观测分类 triggered 恒为 false")
	assert.False(t, out.Results[0].Degraded)
	require.NotNil(t, out.Results[0].Probability)
	assert.InDelta(t, 0.91, *out.Results[0].Probability, 1e-9)
	assert.JSONEq(t,
		`{"model":"m","answers":{"q1":{"type":"noul","noul":0.2}},"usage":{"input":1,"output":1}}`,
		string(out.Body))
}

func TestReplaceMode_SystemOne_MultiToOne_TriggeredAndSafe(t *testing.T) {
	req := parseSOReq(t, soReq2) // q1, q2
	high := makeBinaryCategory("high_cat", "q1", 0.7, 20, risk.DegradeOpen)
	high.Backfill.HighRisk.Probability = floatPtr(0.99)
	high.Backfill.Safe.Probability = floatPtr(0.01)
	low := makeBinaryCategory("low_cat", "q1", 0.7, 10, risk.DegradeOpen)
	low.Backfill.HighRisk.Probability = floatPtr(0.88)
	low.Backfill.Safe.Probability = floatPtr(0.02)

	snap := buildSnapWithMode(t, []risk.Category{low, high}, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)
	assert.Equal(t, []int{0}, plan.ReplacedTargets, "仅移除被接管的 q1，保留未接管的 q2")
	assert.Equal(t, []string{"high_cat", "low_cat"}, plan.Injected)
	// 验证上游请求确实不含 q1、保留 q2、追加 __delens_high_cat 和 __delens_low_cat
	require.Len(t, plan.Request.Questions, 3)
	assert.Equal(t, "q2", plan.Request.Questions[0].ID)
	assert.Equal(t, "__delens_high_cat", plan.Request.Questions[1].ID)
	assert.Equal(t, "__delens_low_cat", plan.Request.Questions[2].ID)

	t.Run("任一触发：取最高优先级触发者的 HighRisk 合成 q1", func(t *testing.T) {
		upstream := makeSoUpstreamResp(
			map[string]float64{"q2": 0.4},
			map[string]float64{"__delens_high_cat": 0.2, "__delens_low_cat": 0.85},
		)
		out, err := custom.Resolve(soAd, req, plan, upstream)
		require.NoError(t, err)
		assert.JSONEq(t,
			`{"model":"m","answers":{"q1":{"type":"noul","noul":0.88},"q2":{"type":"noul","noul":0.4}},"usage":{"input":1,"output":1}}`,
			string(out.Body))
	})

	t.Run("全未触发：取最高优先级接管者的 Safe 合成 q1", func(t *testing.T) {
		upstream := makeSoUpstreamResp(
			map[string]float64{"q2": 0.4},
			map[string]float64{"__delens_high_cat": 0.1, "__delens_low_cat": 0.2},
		)
		out, err := custom.Resolve(soAd, req, plan, upstream)
		require.NoError(t, err)
		assert.JSONEq(t,
			`{"model":"m","answers":{"q1":{"type":"noul","noul":0.01},"q2":{"type":"noul","noul":0.4}},"usage":{"input":1,"output":1}}`,
			string(out.Body))
	})
}

func TestReplaceMode_Decisions_PreservesOrderAndStripsInjected(t *testing.T) {
	dcReq2 := `{"model":"m","input":"hello","questions":[{"type":"predicate","name":"q1","instructions":"是否违规"},{"type":"predicate","name":"q2","instructions":"是否涉黄"}]}`
	req := parseDCReq(t, dcReq2)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	cat.Backfill.Safe.Probability = floatPtr(0.03)
	snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeReplace)

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)
	assert.Equal(t, []int{0}, plan.ReplacedTargets)
	require.Len(t, plan.Request.Questions, 2)
	assert.Equal(t, "q2", plan.Request.Questions[0].ID)
	assert.Equal(t, "__delens_fraud", plan.Request.Questions[1].ID)

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": []any{
			map[string]any{"type": "predicate", "name": "q2", "probability": 0.25},
			map[string]any{"type": "predicate", "name": "__delens_fraud", "probability": 0.1},
		},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)

	var respBody struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &respBody))
	require.Len(t, respBody.Answers, 2)
	assert.Equal(t, "q1", respBody.Answers[0]["name"])
	assert.InDelta(t, 0.03, respBody.Answers[0]["probability"], 1e-9)
	assert.Equal(t, "q2", respBody.Answers[1]["name"])
	assert.InDelta(t, 0.25, respBody.Answers[1]["probability"], 1e-9)
}

func TestReplaceMode_AntiMissAudit_BudgetInsufficientKeepsOriginal(t *testing.T) {
	// System One 上限 16 题：原请求 15 题，映射到 q1 的分类有 3 条（替换需要 15-1+3=17 > 16）
	// 防漏审保护：不得移除 q1，保留原请求 15 题，追加 1 条，其余 2 条记入 Skipped。
	qs := make(map[string]any, 15)
	for i := 1; i <= 15; i++ {
		qs["q"+string(rune('a'+i-1))] = map[string]any{"type": "noul", "instructions": "x"}
	}
	raw, _ := json.Marshal(map[string]any{"model": "m", "state": "hello", "questions": qs})
	req := parseSOReq(t, string(raw))

	cats := []risk.Category{
		makeBinaryCategory("c1", "qa", 0.7, 30, risk.DegradeOpen),
		makeBinaryCategory("c2", "qa", 0.7, 20, risk.DegradeOpen),
		makeBinaryCategory("c3", "qa", 0.7, 10, risk.DegradeOpen),
	}
	snap := buildSnapWithMode(t, cats, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Empty(t, plan.ReplacedTargets, "预算装不下同目标全部分类时不得移除原题")
	assert.Equal(t, []string{"c1"}, plan.Injected)
	assert.Equal(t, []string{"c2", "c3"}, plan.Skipped)
	assert.Len(t, plan.Request.Questions, 16)
}

func TestReplaceMode_HighRiskRenderMismatchNotReplaced(t *testing.T) {
	// 调用方 q1 选项只有 ["ok", "warn"]，自定义分类 safe="ok" 合法但 high_risk="scam" 不在原题选项内。
	// 前置检查必须识别 HighRisk 不可渲染，拒绝替换原题（防止触发高风险时误合成为 safe）。
	soCatReq := `{"model":"m","state":"hello","questions":{"q1":{"type":"choice","criteria":{"ok":"安全","warn":"警告"}}}}`
	req := parseSOReq(t, soCatReq)
	cat := risk.Category{
		Code: "mismatch_hr", Name: "不匹配高风险", Criteria: "判断主题",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindCategorical,
		Question: risk.QuestionDef{Options: []risk.Option{
			{Value: "ok"}, {Value: "scam"},
		}},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{Values: []any{"scam"}},
			Target:   risk.Selector{ID: "q1"},
			HighRisk: risk.Value{Selected: "scam"},
			Safe:     risk.Value{Selected: "ok"},
		},
	}
	snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Empty(t, plan.ReplacedTargets, "HighRisk 无法针对调用方原题渲染时不得替换原题")
}

func TestReplaceMode_FallbackToAppendPreservesGlobalPriority(t *testing.T) {
	// System One 上限 16 题：原请求 14 题（剩余追加预算 2 题）。
	// 候选按优先级：c1(100, target=qa), obs1(80, 纯观测), c2(50, target=qa), c3(10, target=qa), c4(5, target=qa)。
	// qa 组有 4 题，替换需 14-1+4=17 > 16，故 qa 组退回追加；
	// 退回追加时必须遵守全局优先级：纳入 c1(100) 与 obs1(80)，跳过 [c2(50), c3(10), c4(5)]。
	qs := make(map[string]any, 14)
	for i := 0; i < 14; i++ {
		qs["q"+string(rune('a'+i))] = map[string]any{"type": "noul", "instructions": "x"}
	}
	raw, _ := json.Marshal(map[string]any{"model": "m", "state": "hello", "questions": qs})
	req := parseSOReq(t, string(raw))

	obs := risk.Category{
		Code: "obs1", Name: "高优观测", Criteria: "判断是否异常",
		Enabled: true, Inject: true, Priority: 80, Degrade: risk.DegradeOpen,
		Kind: domain.KindBinary, Backfill: nil,
	}
	cats := []risk.Category{
		makeBinaryCategory("c1", "qa", 0.7, 100, risk.DegradeOpen),
		obs,
		makeBinaryCategory("c2", "qa", 0.7, 50, risk.DegradeOpen),
		makeBinaryCategory("c3", "qa", 0.7, 10, risk.DegradeOpen),
		makeBinaryCategory("c4", "qa", 0.7, 5, risk.DegradeOpen),
	}
	snap := buildSnapWithMode(t, cats, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Empty(t, plan.ReplacedTargets)
	assert.Equal(t, []string{"c1", "obs1"}, plan.Injected, "高优先级观测分类不得被低优先级同组分类抢占")
	assert.Equal(t, []string{"c2", "c3", "c4"}, plan.Skipped, "Skipped 必须维持全局优先级降序")
}

func TestAlwaysInject_过滤与仅注入始终分类(t *testing.T) {
	req := parseSOReq(t, `{"model":"m","state":"hello","questions":{"q1":{"type":"noul","instructions":"原题"}}}`)

	normal := makeBinaryCategory("normal_cat", "q1", 0.8, 100, risk.DegradeOpen)
	alwaysMatch := makeBinaryCategory("always_match", "q1", 0.8, 50, risk.DegradeOpen)
	alwaysMatch.AlwaysInject = true
	alwaysOtherTarget := makeBinaryCategory("always_other", "q_not_exist", 0.8, 80, risk.DegradeOpen)
	alwaysOtherTarget.AlwaysInject = true
	alwaysObs := risk.Category{
		Code: "always_obs", Name: "始终观测", Criteria: "判断异常",
		Enabled: true, Inject: true, AlwaysInject: true, Priority: 40, Degrade: risk.DegradeOpen,
		Kind: domain.KindBinary, Backfill: nil,
	}

	snap := buildSnapWithMode(t, []risk.Category{normal, alwaysMatch, alwaysOtherTarget, alwaysObs}, domain.InjectionModeAppend)

	assert.True(t, custom.HasAlwaysInjectCandidates(req, snap))

	planAlways, err := custom.PlanRequestAlwaysOnly(soAd, req, snap)
	require.NoError(t, err)
	assert.Equal(t, []string{"always_match", "always_obs"}, planAlways.Injected, "未命中规则时仅注入适用的 always_inject 分类")

	planFull, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Equal(t, []string{"normal_cat", "always_match", "always_obs"}, planFull.Injected, "命中规则或采样时全量注入")

	// 若仅有目标题不匹配的 always_inject 分类，则对当前请求不触发强制注入
	snapIrrelevant := buildSnapWithMode(t, []risk.Category{normal, alwaysOtherTarget}, domain.InjectionModeAppend)
	assert.False(t, custom.HasAlwaysInjectCandidates(req, snapIrrelevant))
}

func TestPlanRequestForGroup_按策略组隔离分类子集与注入模式(t *testing.T) {
	req := parseSOReq(t, `{"model":"m","state":"hello","questions":{"q1":{"type":"noul","instructions":"原题"}}}`)

	c1 := makeBinaryCategory("c1", "q1", 0.8, 100, risk.DegradeOpen)
	c2 := makeBinaryCategory("c2", "q1", 0.8, 50, risk.DegradeOpen)
	c2.AlwaysInject = true

	var h snapshot.Holder
	subset := []string{"c1"}
	gidReplaceC1 := int64(11)
	empty := []string{}
	gidNone := int64(12)

	require.False(t, h.TryReplace(1, snapshot.Input{
		Categories:    []risk.Category{c1, c2},
		InjectionMode: domain.InjectionModeAppend,
		PolicyGroups: []snapshot.PolicyGroup{
			{ID: gidReplaceC1, Name: "g1", InjectionMode: domain.InjectionModeReplace, CategoryCodes: &subset},
			{ID: gidNone, Name: "g2", InjectionMode: domain.InjectionModeReplace, CategoryCodes: &empty},
		},
	}).Failed())
	snap := h.Load()

	// 全局：append + c1, c2
	planGlobal, err := custom.PlanRequestForGroup(soAd, req, snap, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"c1", "c2"}, planGlobal.Injected)
	assert.Empty(t, planGlobal.ReplacedTargets)
	assert.True(t, custom.HasAlwaysInjectCandidatesForGroup(req, snap, nil))

	// 策略组 1：replace + 仅 c1；因 c2 不在子集内，always_inject 无适用分类
	planG1, err := custom.PlanRequestForGroup(soAd, req, snap, &gidReplaceC1)
	require.NoError(t, err)
	assert.Equal(t, []string{"c1"}, planG1.Injected)
	assert.Equal(t, []int{0}, planG1.ReplacedTargets)
	assert.False(t, custom.HasAlwaysInjectCandidatesForGroup(req, snap, &gidReplaceC1))

	// 策略组 2：空子集不注入且不替换原题
	planG2, err := custom.PlanRequestForGroup(soAd, req, snap, &gidNone)
	require.NoError(t, err)
	assert.Empty(t, planG2.Injected)
	assert.Nil(t, planG2.Request)
}

func TestCrossTypeBackfill_CategoricalToBinary_AppendAndReplace(t *testing.T) {
	cat := risk.Category{
		Code: "content_risk_type", Name: "内容风险细分类", Criteria: "判断内容风险类别",
		Enabled: true, Inject: true, Priority: 20, Degrade: risk.DegradeClose,
		Kind: domain.KindCategorical,
		Question: risk.QuestionDef{Options: []risk.Option{
			{Value: "normal"}, {Value: "ad"}, {Value: "scam"}, {Value: "abuse"},
		}},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{Values: []any{"scam", "abuse"}},
			Target:   risk.Selector{ID: "is_risky", Kind: domain.KindBinary},
			HighRisk: risk.Value{Probability: floatPtr(1.0)},
			Safe:     risk.Value{Probability: floatPtr(0.0)},
		},
	}
	reqSO := parseSOReq(t, `{"model":"m","state":"hi","questions":{"is_risky":{"type":"noul","instructions":"是否违规"}}}`)

	t.Run("SystemOne append 模式：命中 scam 覆写 1.0，未命中 ad 保留原值", func(t *testing.T) {
		snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeAppend)
		plan, err := custom.PlanRequest(soAd, reqSO, snap)
		require.NoError(t, err)
		assert.Equal(t, []string{"content_risk_type"}, plan.Injected)
		assert.Empty(t, plan.ReplacedTargets)

		// 命中 scam -> is_risky 被回填为 1
		upHit, _ := json.Marshal(map[string]any{
			"model": "m",
			"answers": map[string]any{
				"is_risky": map[string]any{"type": "noul", "noul": 0.2},
				"__delens_content_risk_type": map[string]any{
					"type": "choice", "choice": "scam", "confidence": 0.9,
					"probabilities": map[string]any{"normal": 0.05, "ad": 0.05, "scam": 0.85, "abuse": 0.05},
				},
			},
			"usage": map[string]any{"input": 1, "output": 1},
		})
		outHit, err := custom.Resolve(soAd, reqSO, plan, upHit)
		require.NoError(t, err)
		assert.JSONEq(t, `{"model":"m","answers":{"is_risky":{"type":"noul","noul":1}},"usage":{"input":1,"output":1}}`, string(outHit.Body))
		require.Len(t, outHit.Results, 1)
		assert.True(t, outHit.Results[0].Triggered)
		require.NotNil(t, outHit.Results[0].OptionIndex)
		assert.Equal(t, 2, *outHit.Results[0].OptionIndex)

		// 未命中 ad -> is_risky 保留原答案 0.2
		upMiss, _ := json.Marshal(map[string]any{
			"model": "m",
			"answers": map[string]any{
				"is_risky": map[string]any{"type": "noul", "noul": 0.2},
				"__delens_content_risk_type": map[string]any{
					"type": "choice", "choice": "ad", "confidence": 0.8,
					"probabilities": map[string]any{"normal": 0.1, "ad": 0.8, "scam": 0.05, "abuse": 0.05},
				},
			},
			"usage": map[string]any{"input": 1, "output": 1},
		})
		outMiss, err := custom.Resolve(soAd, reqSO, plan, upMiss)
		require.NoError(t, err)
		assert.JSONEq(t, `{"model":"m","answers":{"is_risky":{"type":"noul","noul":0.2}},"usage":{"input":1,"output":1}}`, string(outMiss.Body))
		assert.False(t, outMiss.Results[0].Triggered)
	})

	t.Run("SystemOne replace 模式：移除原题，命中合成 1.0，未命中合成 0.0", func(t *testing.T) {
		snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeReplace)
		plan, err := custom.PlanRequest(soAd, reqSO, snap)
		require.NoError(t, err)
		assert.Equal(t, []int{0}, plan.ReplacedTargets)
		assert.Equal(t, []string{"content_risk_type"}, plan.Injected)
		require.Len(t, plan.Request.Questions, 1)

		upMiss, _ := json.Marshal(map[string]any{
			"model": "m",
			"answers": map[string]any{
				"__delens_content_risk_type": map[string]any{
					"type": "choice", "choice": "ad", "confidence": 0.9,
					"probabilities": map[string]any{"normal": 0.1, "ad": 0.8, "scam": 0.05, "abuse": 0.05},
				},
			},
			"usage": map[string]any{"input": 1, "output": 1},
		})
		outMiss, err := custom.Resolve(soAd, reqSO, plan, upMiss)
		require.NoError(t, err)
		assert.JSONEq(t, `{"model":"m","answers":{"is_risky":{"type":"noul","noul":0}},"usage":{"input":1,"output":1}}`, string(outMiss.Body))

		upHit, _ := json.Marshal(map[string]any{
			"model": "m",
			"answers": map[string]any{
				"__delens_content_risk_type": map[string]any{
					"type": "choice", "choice": "abuse", "confidence": 0.9,
					"probabilities": map[string]any{"normal": 0.05, "ad": 0.05, "scam": 0.1, "abuse": 0.8},
				},
			},
			"usage": map[string]any{"input": 1, "output": 1},
		})
		outHit, err := custom.Resolve(soAd, reqSO, plan, upHit)
		require.NoError(t, err)
		assert.JSONEq(t, `{"model":"m","answers":{"is_risky":{"type":"noul","noul":1}},"usage":{"input":1,"output":1}}`, string(outHit.Body))
	})
}

func TestCrossTypeBackfill_MixedSourcesManyToOne_ReplaceOnDecisions(t *testing.T) {
	// 调用方目标题 q_action 是 Decisions 的 choice（选项 allow / review / block）。
	// 分类 A（binary, 优先级 100）命中写 block；分类 B（ordinal 4级, 优先级 50, min_level=2）命中写 review；均未命中写 allow。
	dcReq := parseDCReq(t, `{
		"model":"m",
		"input":"hi",
		"questions":[{
			"type":"choice",
			"name":"q_action",
			"instructions":"处理动作",
			"choices":[{"value":"allow"},{"value":"review"},{"value":"block"}]
		}]
	}`)

	catBin := risk.Category{
		Code: "fraud_bin", Name: "欺诈二元", Criteria: "是否涉诈",
		Enabled: true, Inject: true, Priority: 100, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.8)},
			Target:   risk.Selector{ID: "q_action", Kind: domain.KindCategorical},
			HighRisk: risk.Value{Selected: "block"},
			Safe:     risk.Value{Selected: "allow"},
		},
	}
	catOrd := risk.Category{
		Code: "abuse_ord", Name: "辱骂分级", Criteria: "评估辱骂等级",
		Enabled: true, Inject: true, Priority: 50, Degrade: risk.DegradeOpen,
		Kind: domain.KindOrdinal,
		Question: risk.QuestionDef{Levels: []risk.Level{
			{Label: "无"}, {Label: "轻"}, {Label: "中"}, {Label: "重"},
		}},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinLevel: intPtr(2)},
			Target:   risk.Selector{ID: "q_action", Kind: domain.KindCategorical},
			HighRisk: risk.Value{Selected: "review"},
			Safe:     risk.Value{Selected: "allow"},
		},
	}

	snap := buildSnapWithMode(t, []risk.Category{catBin, catOrd}, domain.InjectionModeReplace)
	plan, err := custom.PlanRequest(dcAd, dcReq, snap)
	require.NoError(t, err)
	assert.Equal(t, []int{0}, plan.ReplacedTargets)
	assert.Equal(t, []string{"fraud_bin", "abuse_ord"}, plan.Injected)

	mkResp := func(binProb float64, ordLevel int) []byte {
		probs := make([]map[string]any, 4)
		labels := []string{"无", "轻", "中", "重"}
		for i := 0; i < 4; i++ {
			p := 0.0
			if i == ordLevel {
				p = 1.0
			}
			probs[i] = map[string]any{"value": i, "label": labels[i], "probability": p}
		}
		b, _ := json.Marshal(map[string]any{
			"model": "m",
			"answers": []map[string]any{
				{"type": "predicate", "name": "__delens_fraud_bin", "probability": binProb},
				{"type": "score", "name": "__delens_abuse_ord", "score": ordLevel, "confidence": 1.0, "probabilities": probs},
			},
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
		return b
	}

	// 1. 仅 ordinal 触发 -> review
	out1, err := custom.Resolve(dcAd, dcReq, plan, mkResp(0.1, 2))
	require.NoError(t, err)
	assert.Contains(t, string(out1.Body), `"choice":"review"`)
	assert.NotContains(t, string(out1.Body), "__delens_")

	// 2. 两者同时触发 -> 高优 binary 胜出 -> block
	out2, err := custom.Resolve(dcAd, dcReq, plan, mkResp(0.95, 3))
	require.NoError(t, err)
	assert.Contains(t, string(out2.Body), `"choice":"block"`)

	// 3. 均未触发 -> 安全值 allow
	out3, err := custom.Resolve(dcAd, dcReq, plan, mkResp(0.1, 0))
	require.NoError(t, err)
	assert.Contains(t, string(out3.Body), `"choice":"allow"`)
}

func TestCrossTypeBackfill_BinaryToOrdinal_And_KindMismatchSkipped(t *testing.T) {
	dcScoreReq := parseDCReq(t, `{
		"model":"m",
		"input":"hi",
		"questions":[{
			"type":"score",
			"name":"risk_score",
			"instructions":"风险分",
			"levels":[{"label":"无"},{"label":"轻"},{"label":"中"},{"label":"重"}]
		}]
	}`)

	catToScore := risk.Category{
		Code: "fraud_to_score", Name: "欺诈转等级", Criteria: "是否涉诈",
		Enabled: true, Inject: true, AlwaysInject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "risk_score", Kind: domain.KindOrdinal},
			HighRisk: risk.Value{Level: intPtr(3)},
			Safe:     risk.Value{Level: intPtr(0)},
		},
	}
	// 目标题名也是 risk_score，但期望目标类型是 binary（与原请求 score 不匹配），应被静默过滤！
	catWrongTargetKind := risk.Category{
		Code: "wrong_target_kind", Name: "错型分类", Criteria: "是否违规",
		Enabled: true, Inject: true, AlwaysInject: true, Priority: 50, Degrade: risk.DegradeOpen,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "risk_score"}, // 隐式目标类型 binary != ordinal
			HighRisk: risk.Value{Probability: floatPtr(1)},
			Safe:     risk.Value{Probability: floatPtr(0)},
		},
	}

	// 仅有错型分类时，HasAlwaysInjectCandidates 必须返回 false，PlanRequest 静默跳过且不记入 Skipped。
	snapOnlyWrong := buildSnapWithMode(t, []risk.Category{catWrongTargetKind}, domain.InjectionModeAppend)
	assert.False(t, custom.HasAlwaysInjectCandidates(dcScoreReq, snapOnlyWrong))
	planWrong, err := custom.PlanRequest(dcAd, dcScoreReq, snapOnlyWrong)
	require.NoError(t, err)
	assert.Empty(t, planWrong.Injected)
	assert.Empty(t, planWrong.Skipped)
	assert.Nil(t, planWrong.Request)

	// 混合时仅注入类型匹配的 fraud_to_score，且 replace 模式能正确渲染 score=3。
	snapMixed := buildSnapWithMode(t, []risk.Category{catWrongTargetKind, catToScore}, domain.InjectionModeReplace)
	assert.True(t, custom.HasAlwaysInjectCandidates(dcScoreReq, snapMixed))
	plan, err := custom.PlanRequest(dcAd, dcScoreReq, snapMixed)
	require.NoError(t, err)
	assert.Equal(t, []string{"fraud_to_score"}, plan.Injected)
	assert.Empty(t, plan.Skipped)
	assert.Equal(t, []int{0}, plan.ReplacedTargets)

	upBody := []byte(`{"model":"m","answers":[{"type":"predicate","name":"__delens_fraud_to_score","probability":0.9}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	out, err := custom.Resolve(dcAd, dcScoreReq, plan, upBody)
	require.NoError(t, err)
	assert.Contains(t, string(out.Body), `"score":3`)
}

func TestCrossTypeBackfill_ReplacePrecheckRejectsTypoOptionOrOutOfRangeLevel(t *testing.T) {
	soChoiceReq := parseSOReq(t, `{"model":"m","state":"hi","questions":{"q1":{"type":"choice","criteria":{"allow":"允许","block":"拦截"}}}}`)
	catTypo := risk.Category{
		Code: "typo_opt", Name: "拼错选项", Criteria: "是否涉诈",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "q1", Kind: domain.KindCategorical},
			HighRisk: risk.Value{Selected: "blcok"}, // 拼写错误，不在调用方选项内
			Safe:     risk.Value{Selected: "allow"},
		},
	}
	snap1 := buildSnapWithMode(t, []risk.Category{catTypo}, domain.InjectionModeReplace)
	plan1, err := custom.PlanRequest(soAd, soChoiceReq, snap1)
	require.NoError(t, err)
	assert.Empty(t, plan1.ReplacedTargets, "跨类型目标选项不在原题选项内时不得替换原题")

	dcScore3 := parseDCReq(t, `{"model":"m","input":"hi","questions":[{"type":"score","name":"q1","instructions":"评分","levels":[{"label":"低"},{"label":"中"},{"label":"高"}]}]}`)
	catLevelOOB := risk.Category{
		Code: "oob_lvl", Name: "等级越界", Criteria: "是否涉诈",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "q1", Kind: domain.KindOrdinal},
			HighRisk: risk.Value{Level: intPtr(5)}, // 原题仅 3 级（0..2），5 越界
			Safe:     risk.Value{Level: intPtr(0)},
		},
	}
	snap2 := buildSnapWithMode(t, []risk.Category{catLevelOOB}, domain.InjectionModeReplace)
	plan2, err := custom.PlanRequest(dcAd, dcScore3, snap2)
	require.NoError(t, err)
	assert.Empty(t, plan2.ReplacedTargets, "跨类型目标等级超出原题等级数时不得替换原题")

	// Safe 模板拼错选项或等级越界时，replace 前置检查同样不得替换原题。
	catTypoSafe := catTypo
	catTypoSafe.Code = "typo_safe"
	catTypoSafe.Backfill = &risk.Backfill{
		Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
		Target:   risk.Selector{ID: "q1", Kind: domain.KindCategorical},
		HighRisk: risk.Value{Selected: "block"},
		Safe:     risk.Value{Selected: "alow_typo"},
	}
	snap3 := buildSnapWithMode(t, []risk.Category{catTypoSafe}, domain.InjectionModeReplace)
	plan3, err := custom.PlanRequest(soAd, soChoiceReq, snap3)
	require.NoError(t, err)
	assert.Empty(t, plan3.ReplacedTargets, "Safe 目标选项不在原题选项内时不得替换原题")

	catSafeLevelOOB := catLevelOOB
	catSafeLevelOOB.Code = "oob_safe_lvl"
	catSafeLevelOOB.Backfill = &risk.Backfill{
		Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
		Target:   risk.Selector{ID: "q1", Kind: domain.KindOrdinal},
		HighRisk: risk.Value{Level: intPtr(2)},
		Safe:     risk.Value{Level: intPtr(4)},
	}
	snap4 := buildSnapWithMode(t, []risk.Category{catSafeLevelOOB}, domain.InjectionModeReplace)
	plan4, err := custom.PlanRequest(dcAd, dcScore3, snap4)
	require.NoError(t, err)
	assert.Empty(t, plan4.ReplacedTargets, "Safe 目标等级超出原题等级数时不得替换原题")
}

func TestCrossTypeBackfill_AppendRenderFailurePreservesAnswerAndLogsRedactedWarn(t *testing.T) {
	soChoiceReq := parseSOReq(t, `{"model":"m","state":"SECRET_USER_TEXT","questions":{"q1":{"type":"choice","criteria":{"allow":"允许","block":"拦截"}}}}`)
	catTypo := risk.Category{
		Code: "typo_append", Name: "拼错选项", Criteria: "是否涉诈",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "q1", Kind: domain.KindCategorical},
			HighRisk: risk.Value{Selected: "blcok_secret"},
			Safe:     risk.Value{Selected: "allow"},
		},
	}
	snap := buildSnapWithMode(t, []risk.Category{catTypo}, domain.InjectionModeAppend)
	plan, err := custom.PlanRequest(soAd, soChoiceReq, snap)
	require.NoError(t, err)
	require.Equal(t, []string{"typo_append"}, plan.Injected)

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	upBody, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"q1":                   map[string]any{"type": "choice", "choice": "allow", "confidence": 0.9, "probabilities": map[string]any{"allow": 0.9, "block": 0.1}},
			"__delens_typo_append": map[string]any{"type": "noul", "noul": 0.95},
		},
		"usage": map[string]any{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, soChoiceReq, plan, upBody)
	require.NoError(t, err)
	require.Len(t, out.Results, 1)
	assert.True(t, out.Results[0].Triggered, "渲染失败仍须保留审计 triggered=true")
	assert.Contains(t, string(out.Body), `"choice":"allow"`, "append 渲染失败必须保留调用方原答案")

	logged := logBuf.String()
	assert.Contains(t, logged, "category_code=typo_append")
	assert.Contains(t, logged, "target_id=q1")
	assert.Contains(t, logged, "target_kind=categorical")
	assert.NotContains(t, logged, "SECRET_USER_TEXT", "告警日志绝不得包含请求原文")
	assert.NotContains(t, logged, "blcok_secret", "告警日志绝不得包含选项文本")
}

func TestCrossTypeBackfill_DecisionsSameNameDifferentKinds(t *testing.T) {
	// Decisions 允许同一请求存在同名但不同题型的两道调用方题：index=0 为 binary(predicate)，index=1 为 ordinal(score)。
	dcDupNameReq := parseDCReq(t, `{
		"model":"m",
		"input":"hi",
		"questions":[
			{"type":"predicate","name":"risk","instructions":"是否违规"},
			{"type":"score","name":"risk","instructions":"违规等级","levels":[{"label":"无"},{"label":"轻"},{"label":"中"},{"label":"重"}]}
		]
	}`)
	catForOrdinal := risk.Category{
		Code: "fraud_to_ord", Name: "欺诈转等级", Criteria: "是否涉诈",
		Enabled: true, Inject: true, AlwaysInject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: floatPtr(0.5)},
			Target:   risk.Selector{ID: "risk", Kind: domain.KindOrdinal},
			HighRisk: risk.Value{Level: intPtr(3)},
			Safe:     risk.Value{Level: intPtr(0)},
		},
	}

	snap := buildSnapWithMode(t, []risk.Category{catForOrdinal}, domain.InjectionModeReplace)
	assert.True(t, custom.HasAlwaysInjectCandidates(dcDupNameReq, snap))
	plan, err := custom.PlanRequest(dcAd, dcDupNameReq, snap)
	require.NoError(t, err)
	assert.Equal(t, []int{1}, plan.ReplacedTargets, "应精确替换 index=1 的 ordinal 题，保留 index=0 的 binary 题")
	assert.Equal(t, []string{"fraud_to_ord"}, plan.Injected)

	// 上游返回保留的 predicate(0.1) + 注入题(0.95) -> 最终 index=0 保留 0.1，index=1 合成 score=3。
	upBody := []byte(`{"model":"m","answers":[{"type":"predicate","name":"risk","probability":0.1},{"type":"predicate","name":"__delens_fraud_to_ord","probability":0.95}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	out, err := custom.Resolve(dcAd, dcDupNameReq, plan, upBody)
	require.NoError(t, err)
	var resp struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &resp))
	require.Len(t, resp.Answers, 2)
	assert.Equal(t, "predicate", resp.Answers[0]["type"])
	assert.InDelta(t, 0.1, resp.Answers[0]["probability"], 1e-9)
	assert.Equal(t, "score", resp.Answers[1]["type"])
	assert.InDelta(t, 3.0, resp.Answers[1]["score"], 1e-9)
}

func TestCrossTypeBackfill_RemainingPairsAndSameTypeDecoupled(t *testing.T) {
	t.Run("ordinal -> binary（Decisions replace）", func(t *testing.T) {
		dcBin := parseDCReq(t, `{"model":"m","input":"hi","questions":[{"type":"predicate","name":"is_bad","instructions":"是否违规"}]}`)
		cat := risk.Category{
			Code: "sev_to_bin", Name: "等级转二元", Criteria: "评估等级",
			Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind:     domain.KindOrdinal,
			Question: risk.QuestionDef{Levels: []risk.Level{{Label: "无"}, {Label: "低"}, {Label: "高"}}},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinLevel: intPtr(2)},
				Target:   risk.Selector{ID: "is_bad", Kind: domain.KindBinary},
				HighRisk: risk.Value{Probability: floatPtr(0.99)},
				Safe:     risk.Value{Probability: floatPtr(0.01)},
			},
		}
		snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeReplace)
		plan, err := custom.PlanRequest(dcAd, dcBin, snap)
		require.NoError(t, err)
		assert.Equal(t, []int{0}, plan.ReplacedTargets)

		upBody := []byte(`{"model":"m","answers":[{"type":"score","name":"__delens_sev_to_bin","score":2,"confidence":1,"probabilities":[{"value":0,"label":"无","probability":0},{"value":1,"label":"低","probability":0},{"value":2,"label":"高","probability":1}]}],"usage":{"input_tokens":1,"output_tokens":1}}`)
		out, err := custom.Resolve(dcAd, dcBin, plan, upBody)
		require.NoError(t, err)
		assert.Contains(t, string(out.Body), `"probability":0.99`)
	})

	t.Run("categorical -> ordinal（System One replace）", func(t *testing.T) {
		soScore := parseSOReq(t, `{"model":"m","state":"hi","questions":{"sev":{"type":"score","criteria":["0","1","2","3"]}}}`)
		cat := risk.Category{
			Code: "cat_to_ord", Name: "选项转等级", Criteria: "判断类型",
			Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind:     domain.KindCategorical,
			Question: risk.QuestionDef{Options: []risk.Option{{Value: "ok"}, {Value: "scam"}}},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{Values: []any{"scam"}},
				Target:   risk.Selector{ID: "sev", Kind: domain.KindOrdinal},
				HighRisk: risk.Value{Level: intPtr(3)},
				Safe:     risk.Value{Level: intPtr(0)},
			},
		}
		snap := buildSnapWithMode(t, []risk.Category{cat}, domain.InjectionModeReplace)
		plan, err := custom.PlanRequest(soAd, soScore, snap)
		require.NoError(t, err)
		assert.Equal(t, []int{0}, plan.ReplacedTargets)

		upBody := []byte(`{"model":"m","answers":{"__delens_cat_to_ord":{"type":"choice","choice":"scam","confidence":1,"probabilities":{"ok":0,"scam":1}}},"usage":{"input":1,"output":1}}`)
		out, err := custom.Resolve(soAd, soScore, plan, upBody)
		require.NoError(t, err)
		assert.Contains(t, string(out.Body), `"score":3`)
	})

	t.Run("同类型解耦：categorical 源/目标选项名不同 & ordinal 源/目标等级数不同", func(t *testing.T) {
		soChoice := parseSOReq(t, `{"model":"m","state":"hi","questions":{"act":{"type":"choice","criteria":{"caller_pass":"通过","caller_block":"拦截"}}}}`)
		catSameChoice := risk.Category{
			Code: "decoupled_choice", Name: "异名选项", Criteria: "判别风险",
			Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind:     domain.KindCategorical,
			Question: risk.QuestionDef{Options: []risk.Option{{Value: "normal"}, {Value: "scam"}}},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{Values: []any{"scam"}},
				Target:   risk.Selector{ID: "act"},
				HighRisk: risk.Value{Selected: "caller_block"},
				Safe:     risk.Value{Selected: "caller_pass"},
			},
		}
		snap1 := buildSnapWithMode(t, []risk.Category{catSameChoice}, domain.InjectionModeReplace)
		plan1, err := custom.PlanRequest(soAd, soChoice, snap1)
		require.NoError(t, err)
		assert.Equal(t, []int{0}, plan1.ReplacedTargets)
		up1 := []byte(`{"model":"m","answers":{"__delens_decoupled_choice":{"type":"choice","choice":"scam","confidence":1,"probabilities":{"normal":0,"scam":1}}},"usage":{"input":1,"output":1}}`)
		out1, err := custom.Resolve(soAd, soChoice, plan1, up1)
		require.NoError(t, err)
		assert.Contains(t, string(out1.Body), `"choice":"caller_block"`)

		dcScore5 := parseDCReq(t, `{"model":"m","input":"hi","questions":[{"type":"score","name":"lvl5","instructions":"5级","levels":[{"label":"0"},{"label":"1"},{"label":"2"},{"label":"3"},{"label":"4"}]}]}`)
		catSameOrd := risk.Category{
			Code: "decoupled_ord", Name: "异级评分", Criteria: "2级判定",
			Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind:     domain.KindOrdinal,
			Question: risk.QuestionDef{Levels: []risk.Level{{Label: "安全"}, {Label: "危险"}}},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinLevel: intPtr(1)},
				Target:   risk.Selector{ID: "lvl5"},
				HighRisk: risk.Value{Level: intPtr(4)}, // 源仅 2 级，目标有 5 级，写第 4 级
				Safe:     risk.Value{Level: intPtr(0)},
			},
		}
		snap2 := buildSnapWithMode(t, []risk.Category{catSameOrd}, domain.InjectionModeReplace)
		plan2, err := custom.PlanRequest(dcAd, dcScore5, snap2)
		require.NoError(t, err)
		assert.Equal(t, []int{0}, plan2.ReplacedTargets)
		up2 := []byte(`{"model":"m","answers":[{"type":"score","name":"__delens_decoupled_ord","score":1,"confidence":1,"probabilities":[{"value":0,"label":"安全","probability":0},{"value":1,"label":"危险","probability":1}]}],"usage":{"input_tokens":1,"output_tokens":1}}`)
		out2, err := custom.Resolve(dcAd, dcScore5, plan2, up2)
		require.NoError(t, err)
		assert.Contains(t, string(out2.Body), `"score":4`)
	})
}
