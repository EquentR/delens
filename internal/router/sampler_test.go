package router_test

import (
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/router"
)

// seqSource 依次返回给定的随机数，用尽后重复最后一个。
func seqSource(vs ...float64) func() float64 {
	i := 0
	return func() float64 {
		v := vs[min(i, len(vs)-1)]
		i++
		return v
	}
}

func TestRateSampler_按采样率与随机源判定(t *testing.T) {
	tests := []struct {
		name string
		rate float64
		u    float64
		want bool
	}{
		{"零采样率从不采样", 0, 0, false},
		{"零采样率即使随机数为 0 也不采样", 0, 0.0, false},
		{"满采样率总是采样", 1, 0.999999, true},
		{"随机数小于采样率则采样", 0.3, 0.29, true},
		{"随机数等于采样率则不采样（半开区间）", 0.3, 0.3, false},
		{"随机数大于采样率则不采样", 0.3, 0.9, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := router.NewRateSampler(tt.rate, seqSource(tt.u))
			require.NoError(t, err)
			assert.Equal(t, tt.want, s.Sample())
		})
	}
}

func TestNewRateSampler_拒绝非法采样率(t *testing.T) {
	for _, rate := range []float64{-0.01, 1.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := router.NewRateSampler(rate, nil)
		assert.Error(t, err, "采样率 %v 应被拒绝", rate)
	}
}

func TestNewRateSampler_缺省随机源可用(t *testing.T) {
	s, err := router.NewRateSampler(0.5, nil)
	require.NoError(t, err)
	for range 100 {
		s.Sample()
	}
	assert.EqualValues(t, 100, s.Stats().Draws)
}

func TestRateSampler_统计抽样次数与命中次数(t *testing.T) {
	s, err := router.NewRateSampler(0.5, seqSource(0.1, 0.9, 0.2, 0.6, 0.4))
	require.NoError(t, err)
	for range 5 {
		s.Sample()
	}
	st := s.Stats()
	assert.EqualValues(t, 5, st.Draws)
	assert.EqualValues(t, 3, st.Sampled)
	assert.Equal(t, 0.5, st.Rate)
}

func TestRateSampler_并发统计准确(t *testing.T) {
	s, err := router.NewRateSampler(1, nil)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				s.Sample()
			}
		}()
	}
	wg.Wait()
	st := s.Stats()
	assert.EqualValues(t, 4000, st.Draws)
	assert.EqualValues(t, 4000, st.Sampled)
}
