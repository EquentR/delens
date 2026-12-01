package router_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/snapshot"
)

// stubSampler 返回固定结果并记录被调用次数。并发测试会同时调用 Sample，故用互斥锁保护计数；
// 各测试在并发结束后才读取 calls，无需加锁。
type stubSampler struct {
	mu    sync.Mutex
	hit   bool
	calls int
}

func (s *stubSampler) Sample() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.hit
}

// stubBypass 返回固定的短路判定并记录被调用次数。
type stubBypass struct {
	res   adapter.Bypass
	calls int
	min   fixture.Level
}

func (b *stubBypass) fn(min fixture.Level) adapter.Bypass {
	b.calls++
	b.min = min
	return b.res
}

func canBypass() adapter.Bypass { return adapter.Bypass{OK: true, QuestionIndex: -1} }
func cannotBypass(r domain.RouteReason) adapter.Bypass {
	return adapter.Bypass{Reason: r, QuestionIndex: 0}
}

func hitMatch() snapshot.MatchResult {
	return snapshot.MatchResult{Hit: true, RuleIDs: []string{"r1"}, CategoryCodes: []string{"fraud"}}
}

// baseInputs 返回一个“就绪、未命中、未透传、未截断、未采样、可短路”的输入。
func baseInputs() (router.Inputs, *stubSampler, *stubBypass) {
	s := &stubSampler{}
	b := &stubBypass{res: canBypass()}
	return router.Inputs{
		SnapshotReady: true,
		MinLevel:      fixture.LevelDocDerived,
		Bypass:        b.fn,
		Sampler:       s,
	}, s, b
}

func TestDecide_无快照返回未就绪决策(t *testing.T) {
	in, s, b := baseInputs()
	in.SnapshotReady = false
	in.Match = hitMatch()

	d := router.Decide(in)

	assert.False(t, d.Ready)
	assert.Empty(t, d.State)
	assert.False(t, d.CallUpstream)
	assert.False(t, d.Inject)
	assert.Zero(t, s.calls)
	assert.Zero(t, b.calls)
}

func TestDecide_规则表(t *testing.T) {
	tests := []struct {
		name  string
		setup func(in *router.Inputs, s *stubSampler, b *stubBypass)

		wantState  domain.RouteState
		wantReason domain.RouteReason
		wantInject bool
		wantCall   bool
		wantSample int // 期望采样器被调用次数
		wantBypass int // 期望短路判定被调用次数
	}{
		{
			name:      "命中→HIT_UPSTREAM，注入并调用上游",
			setup:     func(in *router.Inputs, s *stubSampler, b *stubBypass) { in.Match = hitMatch() },
			wantState: domain.RouteHitUpstream, wantInject: true, wantCall: true,
		},
		{
			name: "命中优先于采样：不消耗随机源",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Match = hitMatch()
				s.hit = true
			},
			wantState: domain.RouteHitUpstream, wantInject: true, wantCall: true,
		},
		{
			name: "命中且抽取截断→仍是 HIT_UPSTREAM，附带原因码",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Match = hitMatch()
				in.ExtractTruncated = true
			},
			wantState: domain.RouteHitUpstream, wantReason: domain.ReasonExtractTruncated, wantInject: true, wantCall: true,
		},
		{
			name: "命中但请求透传→HIT_UPSTREAM，调用上游但不注入",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Match = hitMatch()
				in.Passthrough = true
				in.PassthroughReason = domain.ReasonUnsupportedFeature
			},
			wantState: domain.RouteHitUpstream, wantReason: domain.ReasonUnsupportedFeature, wantInject: false, wantCall: true,
		},
		{
			name: "命中、透传且截断→原因码取透传原因",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Match = hitMatch()
				in.Passthrough = true
				in.PassthroughReason = domain.ReasonUnparseable
				in.ExtractTruncated = true
			},
			wantState: domain.RouteHitUpstream, wantReason: domain.ReasonUnparseable, wantCall: true,
		},
		{
			name:      "未命中且采样→MISS_SAMPLED_UPSTREAM，注入并调用上游",
			setup:     func(in *router.Inputs, s *stubSampler, b *stubBypass) { s.hit = true },
			wantState: domain.RouteMissSampledUpstream, wantInject: true, wantCall: true, wantSample: 1,
		},
		{
			name: "采样命中优先于短路：不评估短路",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				s.hit = true
				b.res = canBypass()
			},
			wantState: domain.RouteMissSampledUpstream, wantInject: true, wantCall: true, wantSample: 1,
		},
		{
			name: "采样命中且抽取截断→仍采样并附带原因码",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				s.hit = true
				in.ExtractTruncated = true
			},
			wantState: domain.RouteMissSampledUpstream, wantReason: domain.ReasonExtractTruncated,
			wantInject: true, wantCall: true, wantSample: 1,
		},
		{
			name:      "未命中、未采样、可短路→MISS_BYPASS，不调用上游",
			setup:     func(in *router.Inputs, s *stubSampler, b *stubBypass) {},
			wantState: domain.RouteMissBypass, wantSample: 1, wantBypass: 1,
		},
		{
			name: "不可短路：未知类型",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				b.res = cannotBypass(domain.ReasonUnknownQuestionType)
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnknownQuestionType, wantCall: true, wantSample: 1, wantBypass: 1,
		},
		{
			name: "不可短路：安全值未声明",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				b.res = cannotBypass(domain.ReasonSafeValueUndeclared)
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonSafeValueUndeclared, wantCall: true, wantSample: 1, wantBypass: 1,
		},
		{
			name: "不可短路：抽取截断（即使插件认为可短路）→不评估插件",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.ExtractTruncated = true
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonExtractTruncated, wantCall: true, wantSample: 1,
		},
		{
			name: "透传：不支持特性→MISS_FORWARD，不采样、不评估短路、不注入",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Passthrough = true
				in.PassthroughReason = domain.ReasonUnsupportedFeature
				s.hit = true
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnsupportedFeature, wantCall: true,
		},
		{
			name: "透传：无法解析",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Passthrough = true
				in.PassthroughReason = domain.ReasonUnparseable
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnparseable, wantCall: true,
		},
		{
			name: "透传：未知类型（由插件解析阶段给出）",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Passthrough = true
				in.PassthroughReason = domain.ReasonUnknownQuestionType
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnknownQuestionType, wantCall: true,
		},
		{
			name: "透传缺原因码→保守地记为 UNPARSEABLE",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Passthrough = true
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnparseable, wantCall: true,
		},
		{
			name: "插件给出空原因码或未知原因码→保守地记为 UNKNOWN_QUESTION_TYPE",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				b.res = adapter.Bypass{OK: false, Reason: "WHATEVER", QuestionIndex: -1}
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonUnknownQuestionType, wantCall: true, wantSample: 1, wantBypass: 1,
		},
		{
			name: "没有短路判定函数→不短路，原因为安全值未声明",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Bypass = nil
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonSafeValueUndeclared, wantCall: true, wantSample: 1,
		},
		{
			name: "min_level 缺失或非法→不短路（防止等级比较被绕过），原因为配置错误",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.MinLevel = ""
			},
			wantState: domain.RouteMissForward, wantReason: domain.ReasonInvalidMinLevel, wantCall: true, wantSample: 1,
		},
		{
			name: "没有采样器→视为未采样",
			setup: func(in *router.Inputs, s *stubSampler, b *stubBypass) {
				in.Sampler = nil
			},
			wantState: domain.RouteMissBypass, wantBypass: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in, s, b := baseInputs()
			tt.setup(&in, s, b)

			d := router.Decide(in)

			assert.True(t, d.Ready)
			assert.Equal(t, tt.wantState, d.State)
			assert.Equal(t, tt.wantReason, d.Reason)
			assert.Equal(t, tt.wantInject, d.Inject, "是否注入")
			assert.Equal(t, tt.wantCall, d.CallUpstream, "是否调用上游")
			assert.Equal(t, tt.wantSample, s.calls, "采样器调用次数")
			assert.Equal(t, tt.wantBypass, b.calls, "短路判定调用次数")
		})
	}
}

func TestDecide_短路判定使用配置的最低等级(t *testing.T) {
	in, _, b := baseInputs()
	in.MinLevel = fixture.LevelCaptured

	d := router.Decide(in)

	assert.Equal(t, domain.RouteMissBypass, d.State)
	assert.Equal(t, fixture.LevelCaptured, b.min)
}

func TestDecide_采样标记(t *testing.T) {
	in, s, _ := baseInputs()
	s.hit = true
	assert.True(t, router.Decide(in).Sampled)

	in, _, _ = baseInputs()
	assert.False(t, router.Decide(in).Sampled)
}

func TestDecide_无规则始终注入(t *testing.T) {
	t.Run("原本可短路→阻止短路，转为 MISS_FORWARD + ALWAYS_INJECT，仅注入 always_inject 分类", func(t *testing.T) {
		in, s, b := baseInputs()
		in.AlwaysInject = true
		d := router.Decide(in)
		assert.True(t, d.Ready)
		assert.Equal(t, domain.RouteMissForward, d.State)
		assert.Equal(t, domain.ReasonAlwaysInject, d.Reason)
		assert.True(t, d.CallUpstream)
		assert.True(t, d.Inject)
		assert.True(t, d.InjectAlwaysOnly)
		assert.Equal(t, 1, s.calls)
		assert.Equal(t, 1, b.calls)
	})

	t.Run("原本不可短路（安全值未声明）→保留原原因码并仅注入 always_inject 分类", func(t *testing.T) {
		in, _, b := baseInputs()
		in.AlwaysInject = true
		b.res = cannotBypass(domain.ReasonSafeValueUndeclared)
		d := router.Decide(in)
		assert.Equal(t, domain.RouteMissForward, d.State)
		assert.Equal(t, domain.ReasonSafeValueUndeclared, d.Reason)
		assert.True(t, d.CallUpstream)
		assert.True(t, d.Inject)
		assert.True(t, d.InjectAlwaysOnly)
	})

	t.Run("原本抽取截断→保留 EXTRACT_TRUNCATED 并仅注入 always_inject 分类", func(t *testing.T) {
		in, _, _ := baseInputs()
		in.AlwaysInject = true
		in.ExtractTruncated = true
		d := router.Decide(in)
		assert.Equal(t, domain.RouteMissForward, d.State)
		assert.Equal(t, domain.ReasonExtractTruncated, d.Reason)
		assert.True(t, d.CallUpstream)
		assert.True(t, d.Inject)
		assert.True(t, d.InjectAlwaysOnly)
	})

	t.Run("透传请求→即使 AlwaysInject 为真也不注入", func(t *testing.T) {
		in, _, _ := baseInputs()
		in.AlwaysInject = true
		in.Passthrough = true
		in.PassthroughReason = domain.ReasonUnsupportedFeature
		d := router.Decide(in)
		assert.Equal(t, domain.RouteMissForward, d.State)
		assert.Equal(t, domain.ReasonUnsupportedFeature, d.Reason)
		assert.True(t, d.CallUpstream)
		assert.False(t, d.Inject)
		assert.False(t, d.InjectAlwaysOnly)
	})

	t.Run("规则命中或采样命中→走全量注入（InjectAlwaysOnly=false）", func(t *testing.T) {
		in, _, _ := baseInputs()
		in.AlwaysInject = true
		in.Match = hitMatch()
		d := router.Decide(in)
		assert.Equal(t, domain.RouteHitUpstream, d.State)
		assert.True(t, d.Inject)
		assert.False(t, d.InjectAlwaysOnly)

		in2, s2, _ := baseInputs()
		in2.AlwaysInject = true
		s2.hit = true
		d2 := router.Decide(in2)
		assert.Equal(t, domain.RouteMissSampledUpstream, d2.State)
		assert.True(t, d2.Inject)
		assert.False(t, d2.InjectAlwaysOnly)
	})
}

// TestDecide_全组合不变量遍历全部输入组合，核对按状态陈述的规格规则（不重算决策逻辑）。
func TestDecide_全组合不变量(t *testing.T) {
	bypassResults := []adapter.Bypass{canBypass(), cannotBypass(domain.ReasonUnknownQuestionType), cannotBypass(domain.ReasonSafeValueUndeclared)}
	passReasons := []domain.RouteReason{domain.ReasonUnsupportedFeature, domain.ReasonUnparseable, domain.ReasonUnknownQuestionType}
	n := 0
	for _, hit := range []bool{false, true} {
		for _, pass := range []bool{false, true} {
			for _, trunc := range []bool{false, true} {
				for _, sampled := range []bool{false, true} {
					for bi, br := range bypassResults {
						for _, pr := range passReasons {
							n++
							name := fmt.Sprintf("hit=%v pass=%v trunc=%v sampled=%v bypass=%d reason=%s", hit, pass, trunc, sampled, bi, pr)
							in, s, b := baseInputs()
							s.hit, b.res = sampled, br
							in.Passthrough, in.PassthroughReason, in.ExtractTruncated = pass, pr, trunc
							if hit {
								in.Match = hitMatch()
							}

							d := router.Decide(in)

							assert.True(t, d.Ready, name)
							switch d.State {
							case domain.RouteHitUpstream:
								assert.True(t, hit, name)
							case domain.RouteMissSampledUpstream:
								assert.True(t, !hit && !pass && sampled, name)
							case domain.RouteMissBypass:
								assert.True(t, !hit && !pass && !trunc && !sampled && br.OK, name)
							case domain.RouteMissForward:
								assert.True(t, !hit && (pass || !sampled), name)
								assert.NotEmpty(t, d.Reason, "MISS_FORWARD 必须带原因码: "+name)
							default:
								t.Fatalf("Decide 不应产生状态 %q：%s", d.State, name)
							}
							assert.Equal(t, d.State != domain.RouteMissBypass, d.CallUpstream, name)
							if pass || d.State == domain.RouteMissBypass || d.State == domain.RouteMissForward {
								assert.False(t, d.Inject, "透传、短路与转发都不注入: "+name)
							}
							if hit && !pass {
								assert.True(t, d.Inject, name)
							}
						}
					}
				}
			}
		}
	}
	assert.Equal(t, 2*2*2*2*3*3, n)
}
