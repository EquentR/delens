package custom_test

// 完全替换映射模式（full_replace，ADR-0011 / 规格 §4.4）的计划与回填测试。

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/snapshot"
)

func buildFullReplaceSnap(t *testing.T, cats []risk.Category, profiles []risk.Profile) *snapshot.Snapshot {
	t.Helper()
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{Categories: cats, Profiles: profiles, InjectionMode: domain.InjectionModeFullReplace})
	require.False(t, res.Failed(), "快照构建失败：%v", res.RuleErrors)
	require.Empty(t, res.Categories.Excluded)
	require.Empty(t, res.Profiles.Excluded)
	snap := h.Load()
	require.NotNil(t, snap)
	return snap
}

func soBinaryProfile(id string, safe float64, synthesize bool) risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolSystemOne, QuestionID: id, Kind: domain.KindBinary,
		Safe: risk.Value{Probability: floatPtr(safe)}, Synthesize: synthesize,
	}
}

func synthesizedIndices(p custom.Plan) []int {
	out := make([]int, 0, len(p.Synthesized))
	for _, a := range p.Synthesized {
		out = append(out, a.Index)
	}
	return out
}

func callerIDs(req *domain.ParsedRequest) []string {
	var out []string
	for _, q := range req.CallerQuestions() {
		out = append(out, q.ID)
	}
	return out
}

// 每道调用方题按“分类接管 > 档案合成 > 照常上送”确定答案来源。
func TestFullReplace_SystemOne_AnswerSources(t *testing.T) {
	// qa：分类接管目标；qb：可合成档案；qc：档案未开启合成；qd：无档案；qe：可合成档案但安全值无法渲染。
	req := parseSOReq(t, `{"model":"m","state":"hello","questions":{`+
		`"qa":{"type":"noul"},"qb":{"type":"noul"},"qc":{"type":"noul"},"qd":{"type":"noul"},`+
		`"qe":{"type":"choice","criteria":{"ok":"安全","warn":"警告"}}}}`)
	cat := makeBinaryCategory("fraud", "qa", 0.7, 10, risk.DegradeOpen)
	cat.Backfill.HighRisk.Probability = floatPtr(0.99)
	cat.Backfill.Safe.Probability = floatPtr(0.01)
	profiles := []risk.Profile{
		soBinaryProfile("qb", 0.02, true),
		soBinaryProfile("qc", 0.03, false),
		{Protocol: domain.ProtocolSystemOne, QuestionID: "qe", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "bad"}, Synthesize: true},
	}
	snap := buildFullReplaceSnap(t, []risk.Category{cat}, profiles)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	require.NotNil(t, plan.Request)
	assert.Equal(t, []int{0}, plan.ReplacedTargets, "qa 由分类接管")
	assert.Equal(t, []int{1}, synthesizedIndices(plan), "仅 qb 按档案合成")
	assert.Equal(t, []int{0, 1}, plan.ExcludedCallerIndices())
	assert.Equal(t, []string{"qc", "qd", "qe"}, callerIDs(plan.Request), "其余调用方题照常上送")
	require.Len(t, plan.Request.Questions, 4)
	assert.Equal(t, "__delens_fraud", plan.Request.Questions[3].ID)

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": map[string]any{
			"qc":             map[string]any{"type": "noul", "noul": 0.4},
			"qd":             map[string]any{"type": "noul", "noul": 0.5},
			"qe":             map[string]any{"type": "choice", "choice": "warn", "confidence": 0.9, "probabilities": map[string]float64{"ok": 0.1, "warn": 0.9}},
			"__delens_fraud": map[string]any{"type": "noul", "noul": 0.9},
		},
		"usage": map[string]int{"input": 1, "output": 1},
	})
	out, err := custom.Resolve(soAd, req, plan, upstream)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"m","answers":{`+
		`"qa":{"type":"noul","noul":0.99},"qb":{"type":"noul","noul":0.02},`+
		`"qc":{"type":"noul","noul":0.4},"qd":{"type":"noul","noul":0.5},`+
		`"qe":{"type":"choice","choice":"warn","confidence":0.9,"probabilities":{"ok":0.1,"warn":0.9}}},`+
		`"usage":{"input":1,"output":1}}`, string(out.Body))
	require.Len(t, out.Results, 1, "档案合成题不产生分类结果")
	assert.True(t, out.Results[0].Triggered)

	// 响应键顺序与调用方原题序一致。
	var order struct {
		Answers json.RawMessage `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &order))
	dec := json.NewDecoder(bytes.NewReader(order.Answers))
	var keys []string
	_, _ = dec.Token()
	for dec.More() {
		tok, _ := dec.Token()
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		require.NoError(t, dec.Decode(&skip))
	}
	assert.Equal(t, []string{"qa", "qb", "qc", "qd", "qe"}, keys)
}

// 回填目标题接管失败时保留上送，即使它有可合成的档案（保留上游真实判断优先）。
func TestFullReplace_TargetTakeoverFailureKeepsUpstreamDespiteProfile(t *testing.T) {
	req := parseSOReq(t, `{"model":"m","state":"hello","questions":{"q1":{"type":"choice","criteria":{"ok":"安全","warn":"警告"}},"q2":{"type":"noul"}}}`)
	cat := risk.Category{
		Code: "mismatch_hr", Name: "不匹配高风险", Criteria: "判断主题",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeClose,
		Kind:     domain.KindCategorical,
		Question: risk.QuestionDef{Options: []risk.Option{{Value: "ok"}, {Value: "scam"}}},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{Values: []any{"scam"}},
			Target:   risk.Selector{ID: "q1"},
			HighRisk: risk.Value{Selected: "scam"},
			Safe:     risk.Value{Selected: "ok"},
		},
	}
	profiles := []risk.Profile{
		{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "ok"}, Synthesize: true},
		soBinaryProfile("q2", 0.0, true),
	}
	snap := buildFullReplaceSnap(t, []risk.Category{cat}, profiles)

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Empty(t, plan.ReplacedTargets, "HighRisk 无法渲染，不接管 q1")
	assert.Equal(t, []int{1}, synthesizedIndices(plan), "q1 是回填目标，不参与档案合成；q2 照常合成")
	assert.Equal(t, []string{"q1"}, callerIDs(plan.Request))
}

// 没有任何适用分类时不做改写，调用方原题全部照常上送。
func TestFullReplace_NoInjectionNoRewrite(t *testing.T) {
	req := parseSOReq(t, soReq2)
	cat := makeBinaryCategory("other", "q_not_exist", 0.7, 10, risk.DegradeOpen)
	snap := buildFullReplaceSnap(t, []risk.Category{cat}, []risk.Profile{
		soBinaryProfile("q1", 0, true), soBinaryProfile("q2", 0, true),
	})

	plan, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Nil(t, plan.Request)
	assert.Empty(t, plan.Synthesized)
	assert.Empty(t, plan.ExcludedCallerIndices())
}

// 档案合成腾出预算：replace 模式下会被跳过的分类在 full_replace 下全部注入。
func TestFullReplace_FreesBudget(t *testing.T) {
	qs := make(map[string]any, 15)
	var profiles []risk.Profile
	for i := 0; i < 15; i++ {
		id := "q" + string(rune('a'+i))
		qs[id] = map[string]any{"type": "noul", "instructions": "x"}
		if id != "qa" {
			profiles = append(profiles, soBinaryProfile(id, 0.01, true))
		}
	}
	raw, _ := json.Marshal(map[string]any{"model": "m", "state": "hello", "questions": qs})
	req := parseSOReq(t, string(raw))

	obs := func(code string, prio int) risk.Category {
		return risk.Category{
			Code: code, Name: code, Criteria: "判断是否异常",
			Enabled: true, Inject: true, Priority: prio, Degrade: risk.DegradeOpen, Kind: domain.KindBinary,
		}
	}
	cats := []risk.Category{
		makeBinaryCategory("c1", "qa", 0.7, 30, risk.DegradeOpen),
		makeBinaryCategory("c2", "qa", 0.7, 20, risk.DegradeOpen),
		makeBinaryCategory("c3", "qa", 0.7, 10, risk.DegradeOpen),
		obs("o1", 5), obs("o2", 4),
	}

	replacePlan, err := custom.PlanRequest(soAd, req, buildSnapWithMode(t, cats, domain.InjectionModeReplace))
	require.NoError(t, err)
	require.NotEmpty(t, replacePlan.Skipped, "前提：replace 模式预算不足")

	plan, err := custom.PlanRequest(soAd, req, buildFullReplaceSnap(t, cats, profiles))
	require.NoError(t, err)
	assert.Empty(t, plan.Skipped)
	assert.Equal(t, []string{"c1", "c2", "c3", "o1", "o2"}, plan.Injected)
	assert.Equal(t, []int{0}, plan.ReplacedTargets)
	assert.Len(t, plan.Synthesized, 14)
	assert.Empty(t, callerIDs(plan.Request), "调用方原题全部不上送")
	assert.Len(t, plan.Request.Questions, 5)
}

// Decisions：合成题按原题序填回，注入题剥离。
func TestFullReplace_Decisions_PreservesOrder(t *testing.T) {
	req := parseDCReq(t, `{"model":"m","input":"hello","questions":[`+
		`{"type":"predicate","name":"q1","instructions":"是否违规"},`+
		`{"type":"predicate","name":"q2","instructions":"是否涉黄"},`+
		`{"type":"predicate","name":"q3","instructions":"是否广告"}]}`)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	cat.Backfill.Safe.Probability = floatPtr(0.03)
	snap := buildFullReplaceSnap(t, []risk.Category{cat}, []risk.Profile{
		{Protocol: domain.ProtocolDecisions, QuestionID: "q2", Kind: domain.KindBinary, Safe: risk.Value{Probability: floatPtr(0.04)}, Synthesize: true},
	})

	plan, err := custom.PlanRequest(dcAd, req, snap)
	require.NoError(t, err)
	assert.Equal(t, []int{0}, plan.ReplacedTargets)
	assert.Equal(t, []int{1}, synthesizedIndices(plan))
	assert.Equal(t, []string{"q3"}, callerIDs(plan.Request))

	upstream, _ := json.Marshal(map[string]any{
		"model": "m",
		"answers": []any{
			map[string]any{"type": "predicate", "name": "q3", "probability": 0.25},
			map[string]any{"type": "predicate", "name": "__delens_fraud", "probability": 0.1},
		},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	out, err := custom.Resolve(dcAd, req, plan, upstream)
	require.NoError(t, err)
	var body struct {
		Answers []map[string]any `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(out.Body, &body))
	require.Len(t, body.Answers, 3)
	for i, want := range []struct {
		name string
		p    float64
	}{{"q1", 0.03}, {"q2", 0.04}, {"q3", 0.25}} {
		assert.Equal(t, want.name, body.Answers[i]["name"])
		assert.InDelta(t, want.p, body.Answers[i]["probability"], 1e-9)
	}
}

// 策略组可单独覆写为 full_replace；未覆写的全局 replace 模式不做档案合成。
func TestFullReplace_PolicyGroupOverride(t *testing.T) {
	req := parseSOReq(t, soReq2)
	cat := makeBinaryCategory("fraud", "q1", 0.7, 10, risk.DegradeOpen)
	gid := int64(7)
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{
		Categories:    []risk.Category{cat},
		Profiles:      []risk.Profile{soBinaryProfile("q2", 0, true)},
		InjectionMode: domain.InjectionModeReplace,
		PolicyGroups:  []snapshot.PolicyGroup{{ID: gid, Name: "完全替换", InjectionMode: domain.InjectionModeFullReplace}},
	})
	require.False(t, res.Failed())
	snap := h.Load()

	global, err := custom.PlanRequest(soAd, req, snap)
	require.NoError(t, err)
	assert.Empty(t, global.Synthesized)
	assert.Equal(t, []string{"q2"}, callerIDs(global.Request))

	grouped, err := custom.PlanRequestForGroup(soAd, req, snap, &gid)
	require.NoError(t, err)
	assert.Equal(t, []int{1}, synthesizedIndices(grouped))
	assert.Empty(t, callerIDs(grouped.Request))
}
