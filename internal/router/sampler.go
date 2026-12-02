package router

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sync/atomic"
)

// Sampler 是盲测采样器：规则未命中时，决定是否仍调用决策上游（CONTEXT 术语“盲测采样”）。
// 实现必须并发安全。
type Sampler interface {
	// Sample 报告本次请求是否被采样。
	Sample() bool
}

// SamplerStats 是采样器的读取用统计，仅供内部查看，不作为对外指标。
type SamplerStats struct {
	// Rate 是配置的采样率。
	Rate float64
	// Draws 是抽样次数；Sampled 是其中被采样的次数。
	Draws   uint64
	Sampled uint64
}

// RateSampler 按固定采样率采样。随机源可注入，便于测试复现。
type RateSampler struct {
	rate    float64
	source  func() float64
	draws   atomic.Uint64
	sampled atomic.Uint64
}

var _ Sampler = (*RateSampler)(nil)

// NewRateSampler 创建采样器。rate 必须是 [0,1] 内的有限数；source 返回 [0,1) 内的随机数，
// 为 nil 时使用 math/rand/v2 的全局随机源（并发安全）。
func NewRateSampler(rate float64, source func() float64) (*RateSampler, error) {
	if math.IsNaN(rate) || rate < 0 || rate > 1 {
		return nil, fmt.Errorf("采样率 %v 非法：必须是 [0,1] 内的数", rate)
	}
	if source == nil {
		source = rand.Float64
	}
	return &RateSampler{rate: rate, source: source}, nil
}

// Sample 实现 Sampler：随机数落在 [0, rate) 内则采样。采样率为 0 时从不采样、为 1 时总是采样，
// 二者都不消耗随机数。
func (s *RateSampler) Sample() bool {
	s.draws.Add(1)
	var hit bool
	switch {
	case s.rate <= 0:
		hit = false
	case s.rate >= 1:
		hit = true
	default:
		hit = s.source() < s.rate
	}
	if hit {
		s.sampled.Add(1)
	}
	return hit
}

// Rate 返回当前配置的采样率。
func (s *RateSampler) Rate() float64 {
	return s.rate
}

// Stats 返回当前统计（原子读取，各字段之间不保证同一时刻）。
func (s *RateSampler) Stats() SamplerStats {
	return SamplerStats{Rate: s.rate, Draws: s.draws.Load(), Sampled: s.sampled.Load()}
}
