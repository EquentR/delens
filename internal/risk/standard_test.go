package risk_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

func TestOptionKey(t *testing.T) {
	tests := []struct {
		name    string
		in      any
		want    string
		wantErr bool
	}{
		{"字符串原样", "option_a", "option_a", false},
		{"布尔 true", true, "true", false},
		{"布尔 false", false, "false", false},
		{"字符串 true 与布尔 true 同键", "true", "true", false},
		{"数字被拒绝", 1, "", true},
		{"浮点被拒绝", 1.5, "", true},
		{"nil 被拒绝", nil, "", true},
		{"空字符串被拒绝", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := risk.OptionKey(tt.in)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestArgmax(t *testing.T) {
	tests := []struct {
		name string
		in   []float64
		want int
	}{
		{"单一最大", []float64{0.2, 0.5, 0.3}, 1},
		{"并列取较高等级", []float64{0.1, 0.4, 0.4, 0.1}, 2},
		{"全部并列取最高等级", []float64{0.25, 0.25, 0.25, 0.25}, 3},
		{"两级并列", []float64{0.5, 0.5}, 1},
		{"单等级", []float64{1}, 0},
		{"最大在首位", []float64{0.7, 0.2, 0.1}, 0},
		{"空分布", nil, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, risk.Argmax(tt.in))
		})
	}
}

func TestExpectedValue(t *testing.T) {
	tests := []struct {
		name string
		in   []float64
		want float64
	}{
		{"两级均分", []float64{0.5, 0.5}, 0.5},
		{"三级", []float64{0.1, 0.2, 0.7}, 1.6},
		{"确定的最高级", []float64{0, 0, 0, 1}, 3},
		{"空分布", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, tt.want, risk.ExpectedValue(tt.in), 1e-12)
		})
	}
}

func TestNormalize(t *testing.T) {
	t.Run("恰为 1 时原样返回", func(t *testing.T) {
		got, err := risk.Normalize([]float64{0.25, 0.75})
		require.NoError(t, err)
		assert.InDeltaSlice(t, []float64{0.25, 0.75}, got, 1e-12)
	})
	t.Run("容差内被归一化且不改动入参", func(t *testing.T) {
		in := []float64{0.5, 0.5004}
		got, err := risk.Normalize(in)
		require.NoError(t, err)
		assert.InDelta(t, 1.0, got[0]+got[1], 1e-12)
		assert.InDelta(t, 0.5/1.0004, got[0], 1e-12)
		assert.Equal(t, []float64{0.5, 0.5004}, in)
	})
	t.Run("容差内偏小也可归一化", func(t *testing.T) {
		got, err := risk.Normalize([]float64{0.4995, 0.5})
		require.NoError(t, err)
		assert.InDelta(t, 1.0, got[0]+got[1], 1e-12)
	})

	bad := []struct {
		name string
		in   []float64
	}{
		{"和偏大超出容差", []float64{0.5, 0.51}},
		{"和偏小超出容差", []float64{0.4, 0.5}},
		{"空分布", nil},
		{"含负数", []float64{-0.1, 1.1}},
		{"含 NaN", []float64{math.NaN(), 1}},
		{"含 Inf", []float64{math.Inf(1), 0}},
		{"单项大于 1", []float64{1.2, 0}},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := risk.Normalize(tt.in)
			require.Error(t, err)
			assert.ErrorIs(t, err, risk.ErrMalformedDistribution)
		})
	}
}

func TestToleranceConstant(t *testing.T) {
	assert.Equal(t, 1e-3, risk.ProbabilityTolerance)
}

// risk 的同名符号是对 domain 的薄转发：哨兵是同一个值，两侧的 errors.Is 都成立（ADR-0005 附录 B）。
func TestForwardsToDomain(t *testing.T) {
	assert.Same(t, domain.ErrMalformedDistribution, risk.ErrMalformedDistribution)
	assert.Equal(t, domain.ProbabilityTolerance, risk.ProbabilityTolerance)

	_, err := risk.Normalize([]float64{0.4, 0.5})
	assert.ErrorIs(t, err, domain.ErrMalformedDistribution)
	_, err = domain.Normalize([]float64{0.4, 0.5})
	assert.ErrorIs(t, err, risk.ErrMalformedDistribution)

	assert.Equal(t, domain.Argmax([]float64{0.5, 0.5}), risk.Argmax([]float64{0.5, 0.5}))
}

func TestNormalizeMap(t *testing.T) {
	got, err := risk.NormalizeMap(map[string]float64{"true": 0.75, "false": 0.2503})
	require.NoError(t, err)
	assert.InDelta(t, 1.0, got["true"]+got["false"], 1e-12)

	_, err = risk.NormalizeMap(map[string]float64{"true": 0.9, "false": 0.2})
	assert.ErrorIs(t, err, risk.ErrMalformedDistribution)

	_, err = risk.NormalizeMap(nil)
	assert.ErrorIs(t, err, risk.ErrMalformedDistribution)
}

func TestLevelProbabilities(t *testing.T) {
	t.Run("按等级索引排成切片", func(t *testing.T) {
		got, err := risk.LevelProbabilities(map[string]float64{"0": 0.1, "1": 0.2, "2": 0.7}, 3)
		require.NoError(t, err)
		assert.Equal(t, []float64{0.1, 0.2, 0.7}, got)
	})
	t.Run("十级也按等级索引取值", func(t *testing.T) {
		m := map[string]float64{"0": 0, "1": 0.01, "2": 0.02, "3": 0.03, "4": 0.04, "5": 0.05, "6": 0.06, "7": 0.07, "8": 0.08, "9": 0.09}
		got, err := risk.LevelProbabilities(m, 10)
		require.NoError(t, err)
		assert.Equal(t, []float64{0, 0.01, 0.02, 0.03, 0.04, 0.05, 0.06, 0.07, 0.08, 0.09}, got)
	})

	bad := []struct {
		name string
		m    map[string]float64
		n    int
	}{
		{"缺少等级", map[string]float64{"0": 0.5, "2": 0.5}, 3},
		{"多出等级", map[string]float64{"0": 0.5, "1": 0.3, "2": 0.2}, 2},
		{"键不是规范整数", map[string]float64{"0": 0.5, "01": 0.5}, 2},
		{"键不是数字", map[string]float64{"0": 0.5, "x": 0.5}, 2},
		{"等级数非正", map[string]float64{}, 0},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := risk.LevelProbabilities(tt.m, tt.n)
			assert.ErrorIs(t, err, risk.ErrMalformedDistribution)
		})
	}
}
