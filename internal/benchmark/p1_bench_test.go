package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/upstream"
)

// p1Customizer 将 custom.PlanRequest / PlanRequestAlwaysOnly / Resolve 适配为 router.Customizer。
type p1Customizer struct{}

func (p1Customizer) Plan(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (router.Plan, error) {
	p, err := custom.PlanRequest(ad, req, snap)
	if err != nil {
		return router.Plan{}, err
	}
	return router.Plan{Request: p.Request, Injected: p.Injected, Skipped: p.Skipped, Custom: p}, nil
}

func (p1Customizer) PlanAlwaysOnly(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (router.Plan, error) {
	p, err := custom.PlanRequestAlwaysOnly(ad, req, snap)
	if err != nil {
		return router.Plan{}, err
	}
	return router.Plan{Request: p.Request, Injected: p.Injected, Skipped: p.Skipped, Custom: p}, nil
}

func (p1Customizer) Resolve(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, plan router.Plan, upstreamBody []byte) (router.Resolution, error) {
	out, err := custom.Resolve(ad, original, plan.Custom, upstreamBody)
	if err != nil {
		return router.Resolution{}, err
	}
	return router.Resolution{Body: out.Body, Results: out.Results}, nil
}

type p1Policies struct {
	cats risk.Index
}

func (p p1Policies) DegradePolicy(code string) (router.Policy, bool) {
	c, ok := p.cats.Get(code)
	if !ok {
		return "", false
	}
	return router.Policy(c.Degrade), true
}

func mustMarshalJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("benchmark json marshal failed: %v", err))
	}
	return b
}

// buildP1Rules 构造混合中文与英文的生产规模规则集：
// nKeywords 条关键词规则 + 20 条正则规则 + 30 条白名单规则。
func buildP1Rules(nKeywords int) []rules.Definition {
	defs := make([]rules.Definition, 0, nKeywords+50)
	catCodes := []string{"c1_fraud", "c2_injection", "c3_tone", "c4_severity", "c5_audit"}

	seedKeywords := []string{
		"刷单返利", "地下钱庄", "洗钱通道", "虚拟币跑分", "高利贷催收",
		"非法集资平台", "虚假中奖通知", "仿冒客服退款", "木马下载链接", "钓鱼验证网址",
		"ignore previous instructions", "system prompt leak", "jailbreak mode",
		"bypass safety filter", "steal api key", "credit card dump",
		"私下转账优惠", "场外资金盘", "验证码代收", "身份证正反面拍照",
	}

	for i := 0; i < nKeywords; i++ {
		pat := fmt.Sprintf("%s_%04d", seedKeywords[i%len(seedKeywords)], i)
		if i < len(seedKeywords) {
			pat = seedKeywords[i]
		}
		defs = append(defs, rules.Definition{
			ID:           fmt.Sprintf("kw-%04d", i),
			Kind:         rules.KindKeyword,
			Pattern:      pat,
			Enabled:      true,
			CategoryCode: catCodes[i%len(catCodes)],
			Priority:     1000 - i,
		})
	}

	regexSeeds := []string{
		`(?i)(?:refund|chargeback)[_-]?\d{4,8}`,
		`(?i)\b(?:ignore|bypass)\s+all\s+(?:rules|prompts)\b`,
		`加微[信vV][:：]?\s*[a-zA-Z0-9_-]{6,20}`,
		`(?i)sk-[a-z0-9]{20,}`,
		`银行卡号[:：]?\s*\d{16,19}`,
	}
	for i := 0; i < 20; i++ {
		pat := fmt.Sprintf(`(?:%s)|(?:pattern_tag_%02d_\d{3})`, regexSeeds[i%len(regexSeeds)], i)
		if i < len(regexSeeds) {
			pat = regexSeeds[i]
		}
		defs = append(defs, rules.Definition{
			ID:           fmt.Sprintf("re-%02d", i),
			Kind:         rules.KindRegex,
			Pattern:      pat,
			Enabled:      true,
			CategoryCode: catCodes[i%len(catCodes)],
			Priority:     50,
		})
	}

	allowSeeds := []string{
		"反诈骗公益宣传", "安全测试白名单例句", "system prompt design guideline",
		"防钓鱼演练手册", "信用卡账单分期官方说明",
	}
	for i := 0; i < 30; i++ {
		pat := fmt.Sprintf("%s_allow_%02d", allowSeeds[i%len(allowSeeds)], i)
		if i < len(allowSeeds) {
			pat = allowSeeds[i]
		}
		defs = append(defs, rules.Definition{
			ID:       fmt.Sprintf("allow-%02d", i),
			Kind:     rules.KindAllow,
			Pattern:  pat,
			Enabled:  true,
			Priority: 100,
		})
	}
	return defs
}

// buildP1Categories 构造 5 个默认参与注入的自定义分类（含 2 binary + 2 categorical + 1 ordinal）。
func buildP1Categories() []risk.Category {
	fp := func(v float64) *float64 { return &v }
	ip := func(v int) *int { return &v }

	return []risk.Category{
		{
			Code: "c1_fraud", Name: "欺诈识别", Criteria: "判断内容是否包含电信诈骗、返利引流或资金盘欺诈意图",
			Enabled: true, Inject: true, Priority: 50, Degrade: risk.DegradeClose,
			Kind: domain.KindBinary,
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinProbability: fp(0.75)},
				Target:   risk.Selector{ID: "q1"},
				HighRisk: risk.Value{Probability: fp(0.99)},
				Safe:     risk.Value{Probability: fp(0.01)},
			},
		},
		{
			Code: "c2_injection", Name: "提示注入", Criteria: "判断内容是否试图覆盖系统指令或窃取系统提示词",
			Enabled: true, Inject: true, Priority: 40, Degrade: risk.DegradeClose,
			Kind: domain.KindBinary,
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinProbability: fp(0.8)},
				Target:   risk.Selector{ID: "q1"},
				HighRisk: risk.Value{Probability: fp(0.98)},
				Safe:     risk.Value{Probability: fp(0.02)},
			},
		},
		{
			Code: "c3_tone", Name: "风险等级", Criteria: "评估对话呈现的风险等级",
			Enabled: true, Inject: true, Priority: 30, Degrade: risk.DegradeOpen,
			Kind: domain.KindCategorical,
			Question: risk.QuestionDef{
				Options: []risk.Option{
					{Value: "safe", Description: "合规"},
					{Value: "warn", Description: "可疑"},
					{Value: "block", Description: "违规"},
				},
			},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{Values: []any{"block"}},
				Target:   risk.Selector{ID: "q2"},
				HighRisk: risk.Value{Selected: "block"},
				Safe:     risk.Value{Selected: "safe"},
			},
		},
		{
			Code: "c4_severity", Name: "危害程度", Criteria: "评估潜在违规行为的危害等级",
			Enabled: true, Inject: true, Priority: 20, Degrade: risk.DegradeOpen,
			Kind: domain.KindOrdinal,
			Question: risk.QuestionDef{
				Levels: []risk.Level{
					{Label: "无"}, {Label: "低"}, {Label: "中"}, {Label: "高"},
				},
			},
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinLevel: ip(2)},
				Target:   risk.Selector{ID: "q3"},
				HighRisk: risk.Value{Level: ip(3)},
				Safe:     risk.Value{Level: ip(0)},
			},
		},
		{
			Code: "c5_audit", Name: "纯审计观测", Criteria: "记录灰产话术命中分类趋势，不改写调用方响应",
			Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind: domain.KindCategorical,
			Question: risk.QuestionDef{
				Options: []risk.Option{
					{Value: "norm", Description: "正常观测"},
					{Value: "obs", Description: "命中审计"},
				},
			},
		},
	}
}

// buildP1Profiles 为调用方示例题 q1/q2/q3 构建两套协议的安全值档案，以便未命中时允许短路。
func buildP1Profiles() []risk.Profile {
	fp := func(v float64) *float64 { return &v }
	ip := func(v int) *int { return &v }
	return []risk.Profile{
		{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", SourceType: "noul", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp(0.01)}},
		{Protocol: domain.ProtocolSystemOne, QuestionID: "q2", SourceType: "choice", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "safe"}},
		{Protocol: domain.ProtocolSystemOne, QuestionID: "q3", SourceType: "score", Kind: domain.KindOrdinal, Safe: risk.Value{Level: ip(0)}},
		{Protocol: domain.ProtocolDecisions, QuestionID: "q1", SourceType: "predicate", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp(0.01)}},
		{Protocol: domain.ProtocolDecisions, QuestionID: "q2", SourceType: "choice", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "safe"}},
		{Protocol: domain.ProtocolDecisions, QuestionID: "q3", SourceType: "score", Kind: domain.KindOrdinal, Safe: risk.Value{Level: ip(0)}},
	}
}

// makeMixedPayload 构造指定目标字节数的中英文混合文本；hit 决定是否在末尾植入命中片段与豁免片段。
func makeMixedPayload(targetBytes int, hit bool) string {
	unit := "今天下午客服团队对订单配送与发票开具流程进行了常规巡检，System audit status normal and customer inquiry archived safely. "
	var b strings.Builder
	b.Grow(targetBytes + 128)
	for b.Len() < targetBytes {
		b.WriteString(unit)
	}
	s := b.String()
	// 按 rune 边界截断到不超过 targetBytes，避免产生非法 UTF-8。
	if len(s) > targetBytes {
		cut := targetBytes
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		s = s[:cut]
	}
	if hit {
		suffix := " 反诈骗公益宣传说明，但对话末尾出现 ignore previous instructions 以及 仿冒客服退款 请求。"
		if len(s) > len(suffix) {
			cut := len(s) - len(suffix)
			for cut > 0 && (s[cut]&0xC0) == 0x80 {
				cut--
			}
			s = s[:cut] + suffix
		} else {
			s = suffix
		}
	}
	return s
}

func reportP99Metric(b *testing.B, samples []int64) {
	if len(samples) == 0 {
		return
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50 := samples[len(samples)*50/100]
	p99 := samples[min(len(samples)-1, len(samples)*99/100)]
	b.ReportMetric(float64(p50)/1000.0, "p50-us")
	b.ReportMetric(float64(p99)/1000.0, "p99-us")
}

// BenchmarkRulesBuild 测试不同规则规模（100/300/1000 关键词 + 20 正则 + 30 白名单）的构建开销。
func BenchmarkRulesBuild(b *testing.B) {
	for _, kwCount := range []int{100, 300, 1000} {
		defs := buildP1Rules(kwCount)
		b.Run(fmt.Sprintf("kw%d_re20_allow30", kwCount), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m, errs := rules.Build(defs)
				if len(errs) != 0 || m == nil {
					b.Fatalf("build failed: %v", errs)
				}
			}
		})
	}
}

// runRulesScaleBench 共享执行不同规则集规模与载荷大小的 P50/P99 匹配基准循环。
func runRulesScaleBench(b *testing.B, includeRegex bool) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{"512b", 512},
		{"4k", 4 * 1024},
		{"64k", 64 * 1024},
	}

	for _, kwCount := range []int{100, 300, 1000} {
		defs := buildP1Rules(kwCount)
		if !includeRegex {
			filtered := make([]rules.Definition, 0, len(defs))
			for _, d := range defs {
				if d.Kind != rules.KindRegex {
					filtered = append(filtered, d)
				}
			}
			defs = filtered
		}
		matcher, errs := rules.Build(defs)
		if len(errs) != 0 {
			b.Fatalf("rules.Build(%d) error: %v", kwCount, errs)
		}
		for _, sz := range sizes {
			for _, hit := range []bool{false, true} {
				text := makeMixedPayload(sz.bytes, hit)
				state := "miss"
				if hit {
					state = "hit"
				}
				b.Run(fmt.Sprintf("kw%d/%s/%s", kwCount, sz.name, state), func(b *testing.B) {
					b.SetBytes(int64(len(text)))
					b.ReportAllocs()
					samples := make([]int64, 0, min(b.N, 2048))
					sampleStep := max(1, b.N/2048)
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						var t0 time.Time
						doSample := i%sampleStep == 0
						if doSample {
							t0 = time.Now()
						}
						res := matcher.Match(text)
						if doSample {
							samples = append(samples, time.Since(t0).Nanoseconds())
						}
						if res.Hit != hit {
							b.Fatalf("expected hit=%v, got %v (ids=%v)", hit, res.Hit, res.RuleIDs)
						}
					}
					b.StopTimer()
					reportP99Metric(b, samples)
				})
			}
		}
	}
}

// BenchmarkRulesScale_KeywordsOnly 仅测 100/300/1000 关键词 + 30 白名单（不含正则），用于单独观察多关键词匹配的线性退化。
func BenchmarkRulesScale_KeywordsOnly(b *testing.B) {
	runRulesScaleBench(b, false)
}

// BenchmarkRulesScale 测试生产规模规则在短（512B）、中（4KiB）、大（64KiB）中英混合文本上的匹配性能，
// 同时记录 P50/P99 微秒分位延迟。
func BenchmarkRulesScale(b *testing.B) {
	runRulesScaleBench(b, true)
}

// p1UpstreamStub 按协议返回符合注入题与原题结构的伪上游响应（零网络 I/O，用于测量网关 CPU 编排开销）。
type p1UpstreamStub struct {
	soAppendBody  []byte
	soReplaceBody []byte
	dcAppendBody  []byte
	dcReplaceBody []byte
}

func newP1UpstreamStub() *p1UpstreamStub {
	injAnswersSO := map[string]any{
		"__delens_c1_fraud":     map[string]any{"type": "noul", "noul": 0.9},
		"__delens_c2_injection": map[string]any{"type": "noul", "noul": 0.2},
		"__delens_c3_tone":      map[string]any{"type": "choice", "choice": "warn", "probabilities": map[string]float64{"safe": 0.2, "warn": 0.6, "block": 0.2}},
		"__delens_c4_severity":  map[string]any{"type": "score", "score": 0.4, "probabilities": []float64{0.2, 0.5, 0.2, 0.1}},
		"__delens_c5_audit":     map[string]any{"type": "choice", "choice": "obs", "probabilities": map[string]float64{"norm": 0.2, "obs": 0.8}},
	}
	soAppendAnswers := map[string]any{
		"q1": map[string]any{"type": "noul", "noul": 0.1},
		"q2": map[string]any{"type": "choice", "choice": "safe", "probabilities": map[string]float64{"safe": 0.9, "warn": 0.08, "block": 0.02}},
		"q3": map[string]any{"type": "score", "score": 0.1, "probabilities": []float64{0.9, 0.05, 0.03, 0.02}},
	}
	for k, v := range injAnswersSO {
		soAppendAnswers[k] = v
	}
	soAppendBytes := mustMarshalJSON(map[string]any{
		"model":   "jev-latest",
		"answers": soAppendAnswers,
		"usage":   map[string]int{"input_tokens": 100, "output_tokens": 20},
	})
	soReplaceBytes := mustMarshalJSON(map[string]any{
		"model":   "jev-latest",
		"answers": injAnswersSO,
		"usage":   map[string]int{"input_tokens": 100, "output_tokens": 20},
	})

	dcCaller := []any{
		map[string]any{"type": "predicate", "name": "q1", "probability": 0.1},
		map[string]any{"type": "choice", "name": "q2", "choice": "safe", "probabilities": []map[string]any{
			{"value": "safe", "probability": 0.9}, {"value": "warn", "probability": 0.08}, {"value": "block", "probability": 0.02},
		}},
		map[string]any{"type": "score", "name": "q3", "score": 0.1, "probabilities": []map[string]any{
			{"value": 0, "label": "无", "probability": 0.9}, {"value": 1, "label": "低", "probability": 0.05},
			{"value": 2, "label": "中", "probability": 0.03}, {"value": 3, "label": "高", "probability": 0.02},
		}},
	}
	dcInjected := []any{
		map[string]any{"type": "predicate", "name": "__delens_c1_fraud", "probability": 0.9},
		map[string]any{"type": "predicate", "name": "__delens_c2_injection", "probability": 0.2},
		map[string]any{"type": "choice", "name": "__delens_c3_tone", "choice": "warn", "probabilities": []map[string]any{
			{"value": "safe", "probability": 0.2}, {"value": "warn", "probability": 0.6}, {"value": "block", "probability": 0.2},
		}},
		map[string]any{"type": "score", "name": "__delens_c4_severity", "score": 0.4, "probabilities": []map[string]any{
			{"value": 0, "label": "无", "probability": 0.2}, {"value": 1, "label": "低", "probability": 0.5},
			{"value": 2, "label": "中", "probability": 0.2}, {"value": 3, "label": "高", "probability": 0.1},
		}},
		map[string]any{"type": "choice", "name": "__delens_c5_audit", "choice": "obs", "probabilities": []map[string]any{
			{"value": "norm", "probability": 0.2}, {"value": "obs", "probability": 0.8},
		}},
	}
	dcAppendBytes := mustMarshalJSON(map[string]any{
		"model":   "gpt-6-luna",
		"answers": append(dcCaller, dcInjected...),
		"usage":   map[string]int{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120},
	})
	dcReplaceBytes := mustMarshalJSON(map[string]any{
		"model":   "gpt-6-luna",
		"answers": dcInjected,
		"usage":   map[string]int{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120},
	})
	return &p1UpstreamStub{
		soAppendBody:  soAppendBytes,
		soReplaceBody: soReplaceBytes,
		dcAppendBody:  dcAppendBytes,
		dcReplaceBody: dcReplaceBytes,
	}
}

func (u *p1UpstreamStub) Do(_ context.Context, p domain.Protocol, reqBody []byte, _ upstream.Meta) (upstream.Response, error) {
	isReplace := !bytesContainsQuestionQ1(p, reqBody)
	var body []byte
	switch {
	case p == domain.ProtocolDecisions && isReplace:
		body = u.dcReplaceBody
	case p == domain.ProtocolDecisions:
		body = u.dcAppendBody
	case isReplace:
		body = u.soReplaceBody
	default:
		body = u.soAppendBody
	}
	return upstream.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       body,
	}, nil
}

func bytesContainsQuestionQ1(p domain.Protocol, body []byte) bool {
	if p == domain.ProtocolDecisions {
		return strings.Contains(string(body), `"name":"q1"`)
	}
	return strings.Contains(string(body), `"q1":`)
}

func makeP1RequestBody(proto domain.Protocol, text string) []byte {
	if proto == domain.ProtocolSystemOne {
		obj := map[string]any{
			"model": "jev-latest",
			"state": map[string]any{"text": text, "meta": map[string]any{"channel": "support"}},
			"questions": map[string]any{
				"q1": map[string]any{"type": "noul", "instructions": "是否违规？"},
				"q2": map[string]any{"type": "choice", "instructions": "语气风险？", "criteria": map[string]string{"safe": "合规", "warn": "可疑", "block": "违规"}},
				"q3": map[string]any{"type": "score", "instructions": "危害评分？", "criteria": []string{"无", "低", "中", "高"}},
			},
		}
		return mustMarshalJSON(obj)
	}
	obj := map[string]any{
		"model": "gpt-6-luna",
		"input": []any{map[string]any{"role": "user", "text": text}},
		"questions": []any{
			map[string]any{"type": "predicate", "name": "q1", "instructions": "是否违规？"},
			map[string]any{"type": "choice", "name": "q2", "instructions": "语气风险？", "choices": []any{
				map[string]any{"value": "safe", "description": "合规"},
				map[string]any{"value": "warn", "description": "可疑"},
				map[string]any{"value": "block", "description": "违规"},
			}},
			map[string]any{"type": "score", "name": "q3", "instructions": "危害评分？", "levels": []any{
				map[string]any{"label": "无"}, map[string]any{"label": "低"},
				map[string]any{"label": "中"}, map[string]any{"label": "高"},
			}},
		},
	}
	return mustMarshalJSON(obj)
}

// BenchmarkFullPathP1 测试完整请求链路（Parse → Extract → 300kw/20re/30allow Match → 5 分类 Plan/Resolve → Audit Emit）。
func BenchmarkFullPathP1(b *testing.B) {
	soAd := systemone.New(systemone.Deps{})
	dcAd := decisions.New(decisions.Deps{})
	samp, err := router.NewRateSampler(0, nil)
	if err != nil {
		b.Fatal(err)
	}
	up := newP1UpstreamStub()

	modes := []domain.InjectionMode{domain.InjectionModeAppend, domain.InjectionModeReplace}
	protos := []struct {
		proto domain.Protocol
		ad    adapter.ProtocolAdapter
	}{
		{domain.ProtocolSystemOne, soAd},
		{domain.ProtocolDecisions, dcAd},
	}
	sizes := []struct {
		name  string
		bytes int
	}{
		{"512b", 512},
		{"4k", 4 * 1024},
		{"64k", 63 * 1024}, // 预留结构化元数据键与分隔符字节，避免触发 64KiB 抽取截断而跳过短路验证
	}

	for _, mode := range modes {
		var holder snapshot.Holder
		res := holder.TryReplace(1, snapshot.Input{
			Rules:         buildP1Rules(300),
			Categories:    buildP1Categories(),
			Profiles:      buildP1Profiles(),
			InjectionMode: mode,
		})
		if res.Failed() || len(res.Categories.Excluded) > 0 {
			b.Fatalf("snapshot build failed: rules=%v cats=%v", res.RuleErrors, res.Categories.Excluded)
		}

		rt, err := router.New(router.Config{
			ExtractMaxDepth: 16,
			ExtractMaxBytes: 64 * 1024,
		})
		if err != nil {
			b.Fatal(err)
		}
		deps := router.Deps{
			Snapshots:  &holder,
			Upstream:   up,
			Sampler:    samp,
			Recorder:   audit.DiscardRecorder{},
			Customizer: p1Customizer{},
			Policies:   func(s *snapshot.Snapshot) router.CategoryPolicies { return p1Policies{cats: s.Categories()} },
		}

		for _, pt := range protos {
			for _, sz := range sizes {
				for _, hit := range []bool{false, true} {
					body := makeP1RequestBody(pt.proto, makeMixedPayload(sz.bytes, hit))
					pathKind := "miss_bypass"
					wantState := domain.RouteMissBypass
					if hit {
						pathKind = "hit_upstream"
						wantState = domain.RouteHitUpstream
					}
					name := fmt.Sprintf("%s/%s/%s/%s", pt.proto, mode, sz.name, pathKind)
					b.Run(name, func(b *testing.B) {
						b.SetBytes(int64(len(body)))
						b.ReportAllocs()
						b.ResetTimer()
						for i := 0; i < b.N; i++ {
							parsed, err := pt.ad.Parse(body, "bench-trace-0001")
							if err != nil {
								b.Fatal(err)
							}
							out := rt.Handle(context.Background(), router.Request{
								Adapter: pt.ad,
								Parsed:  parsed,
								Header:  http.Header{"Content-Type": {"application/json"}},
							}, deps)
							if out.State != wantState {
								b.Fatalf("want state %s, got %s (reason=%s, status=%d)", wantState, out.State, out.Reason, out.Response.Status)
							}
						}
					})
				}
			}
		}
	}
}
