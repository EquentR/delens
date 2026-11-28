// Package benchmark 提供"抽取 + 匹配 + 路由"链路的基准测试脚手架。
//
// 生成数据纯合成，不代表真实流量或生产规模。
// 结果仅用于基线登记与回归对比，不作为对外性能承诺（信息缺口 I-07）。
//
// 运行命令：
//
//	go test -bench . ./internal/benchmark/ -benchtime=3s
package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/EquentR/delens/internal/adapter/adaptertest/fakeadapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/extract"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

// ---- 合成数据生成器 ----

// genRequestBody 生成包含 n 道问题的合成 JSON 请求体，仅用于基准测试。
func genRequestBody(n int) []byte {
	questions := make([]string, n)
	for i := range questions {
		switch i % 3 {
		case 0:
			questions[i] = fmt.Sprintf(`{"id":"q%d","type":"binary"}`, i)
		case 1:
			questions[i] = fmt.Sprintf(`{"id":"q%d","type":"categorical","options":["a","b","c"]}`, i)
		default:
			questions[i] = fmt.Sprintf(`{"id":"q%d","type":"ordinal","levels":5}`, i)
		}
	}
	return []byte(`{"model":"bench-model","state":{"text":"合成基准文本，不含风险词汇"},"questions":[` +
		strings.Join(questions, ",") + `]}`)
}

// genRequestBodyWithHit 生成包含关键词命中的合成请求体。
func genRequestBodyWithHit(n int) []byte {
	questions := make([]string, n)
	for i := range questions {
		questions[i] = fmt.Sprintf(`{"id":"q%d","type":"binary"}`, i)
	}
	return []byte(`{"model":"bench-model","state":{"text":"合成基准文本，包含敏感词汇 badword 以触发规则"},"questions":[` +
		strings.Join(questions, ",") + `]}`)
}

// genNestedPayload 生成合成的嵌套 any 树（已解码为 Go 值），用于 Extract 基准。
func genNestedPayload(depth, breadth int) any {
	if depth == 0 {
		return "叶节点合成文本"
	}
	m := make(map[string]any, breadth)
	for i := 0; i < breadth; i++ {
		m[fmt.Sprintf("key%d", i)] = genNestedPayload(depth-1, breadth)
	}
	return m
}

// ---- 单层基准 ----

// BenchmarkExtract 基准测试载荷抽取器，使用合成嵌套数据。
// 合成数据，非代表性规模，仅用于基线登记。
func BenchmarkExtract(b *testing.B) {
	for _, tc := range []struct {
		name    string
		depth   int
		breadth int
	}{
		{"浅层/2×2", 2, 2},
		{"中层/4×4", 4, 4},
		{"深层/8×4", 8, 4},
	} {
		payload := genNestedPayload(tc.depth, tc.breadth)
		payloadBytes, _ := json.Marshal(payload)
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(payloadBytes)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = extract.Extract(payload, extract.Options{})
			}
		})
	}
}

// BenchmarkRulesMatch 基准测试规则匹配器，使用合成文本。
// 合成数据，非代表性规模，仅用于基线登记。
func BenchmarkRulesMatch(b *testing.B) {
	for _, tc := range []struct {
		name      string
		ruleCount int
		hit       bool
		text      string
	}{
		{"10规则_不命中", 10, false, "正常合成文本，不含风险词汇"},
		{"10规则_命中", 10, true, "含有 keyword0 敏感内容需拦截"},
		{"100规则_不命中", 100, false, "正常合成文本，不含风险词汇"},
		{"100规则_命中", 100, true, "含有 keyword0 敏感内容需拦截"},
	} {
		defs := make([]rules.Definition, tc.ruleCount)
		for i := range defs {
			defs[i] = rules.Definition{
				ID:      fmt.Sprintf("rule%d", i),
				Kind:    rules.KindKeyword,
				Pattern: fmt.Sprintf("keyword%d", i),
				Enabled: true,
			}
		}
		matcher, errs := rules.Build(defs)
		if len(errs) > 0 {
			b.Fatalf("构建匹配器失败：%v", errs)
		}
		text := tc.text
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = matcher.Match(text)
			}
		})
	}
}

// ---- 链路基准 ----

// 链路基准使用合成协议与假上游，不依赖数据库，不设性能断言。

// benchUpstream 是返回预定义响应的假上游，用于链路基准。
type benchUpstream struct {
	body []byte
}

func (u *benchUpstream) Do(_ context.Context, _ domain.Protocol, _ []byte, _ upstream.Meta) (upstream.Response, error) {
	return upstream.Response{StatusCode: http.StatusOK, Body: u.body}, nil
}

// discardRecorder 丢弃审计事件（基准测试用）。
type discardRecorder struct{}

func (discardRecorder) Emit(_ audit.Event) {}

// newBenchSnapshot 构建包含关键词规则的快照（基准使用，无分类与问题档案）。
func newBenchSnapshot(b *testing.B) *snapshot.Holder {
	b.Helper()
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true},
		},
	})
	if res.Failed() {
		b.Fatalf("快照构建失败：%v", res.RuleErrors)
	}
	return &h
}

// BenchmarkRouter_抽取匹配路由_未命中 基准"抽取 + 匹配 + 路由（MISS_FORWARD）"链路。
// 无上游调用，合成数据，非代表性规模，仅用于基线登记。
func BenchmarkRouter_抽取匹配路由_未命中(b *testing.B) {
	for _, qCount := range []int{1, 4, 16} {
		qCount := qCount
		h := newBenchSnapshot(b)
		body := genRequestBody(qCount)
		ad := fakeadapter.New(fakeadapter.Faults{})
		rt, err := router.New(router.Config{MinLevel: fixture.LevelDocDerived})
		if err != nil {
			b.Fatal(err)
		}
		tid := trace.New()
		deps := router.Deps{
			Snapshots: h,
			Recorder:  discardRecorder{},
		}

		b.Run(fmt.Sprintf("q%d", qCount), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				parsed, err := ad.Parse(body, tid)
				if err != nil {
					b.Fatal(err)
				}
				out := rt.Handle(context.Background(), router.Request{
					Adapter: ad,
					Parsed:  parsed,
					Header:  http.Header{},
				}, deps)
				_ = out
			}
		})
	}
}

// BenchmarkRouter_抽取匹配路由_命中上游 基准"抽取 + 匹配 + 路由（HIT_UPSTREAM）+ 假上游"链路。
// 合成数据，非代表性规模，仅用于基线登记。
func BenchmarkRouter_抽取匹配路由_命中上游(b *testing.B) {
	for _, qCount := range []int{1, 4} {
		qCount := qCount
		h := newBenchSnapshot(b)
		respBody := buildFakeResponse(qCount)
		fakeUp := &benchUpstream{body: respBody}
		body := genRequestBodyWithHit(qCount)
		ad := fakeadapter.New(fakeadapter.Faults{})
		rt, err := router.New(router.Config{MinLevel: fixture.LevelDocDerived})
		if err != nil {
			b.Fatal(err)
		}
		tid := trace.New()
		deps := router.Deps{
			Snapshots: h,
			Upstream:  fakeUp,
			Recorder:  discardRecorder{},
		}

		b.Run(fmt.Sprintf("q%d_上游", qCount), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				parsed, err := ad.Parse(body, tid)
				if err != nil {
					b.Fatal(err)
				}
				out := rt.Handle(context.Background(), router.Request{
					Adapter: ad,
					Parsed:  parsed,
					Header:  http.Header{},
				}, deps)
				_ = out
			}
		})
	}
}

// ---- 辅助 ----

func buildFakeResponse(n int) []byte {
	answers := make([]string, n)
	for i := range answers {
		answers[i] = fmt.Sprintf(`{"id":"q%d","type":"binary","p":0.1}`, i)
	}
	body, _ := json.Marshal(map[string]any{
		"model":   "bench-model",
		"answers": json.RawMessage("[" + strings.Join(answers, ",") + "]"),
		"usage":   map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
	return body
}
