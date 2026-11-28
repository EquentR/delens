package risk_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

func binaryResult(p float64) domain.StandardResult {
	return domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: p}}
}

func categoricalResult(selected any, probs map[string]float64) domain.StandardResult {
	return domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{SelectedValue: selected, Probabilities: probs}}
}

func ordinalResult(levelCount int, probs map[string]float64) domain.StandardResult {
	return domain.StandardResult{Kind: domain.KindOrdinal, Ordinal: &domain.OrdinalResult{
		Probabilities: probs, LevelCount: levelCount, SourceScoreSemantics: domain.ScoreExpectedValue,
	}}
}

func TestCategoryTriggered_binary(t *testing.T) {
	c := validBinary() // 阈值 0.8
	tests := []struct {
		name string
		p    float64
		want bool
	}{
		{"高于阈值", 0.95, true},
		{"恰等于阈值", 0.8, true},
		{"低于阈值", 0.79, false},
		{"零", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Triggered(binaryResult(tt.p))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCategoryTriggered_categorical(t *testing.T) {
	c := validCategorical() // 触发集合 {"scam", true}
	probs := map[string]float64{"safe": 0.2, "scam": 0.7, "true": 0.1}
	tests := []struct {
		name     string
		selected any
		want     bool
	}{
		{"选中集合内的字符串", "scam", true},
		{"选中集合外的选项", "safe", false},
		{"选中布尔 true", true, true},
		{"字符串 \"true\" 与布尔 true 同键", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Triggered(categoricalResult(tt.selected, probs))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCategoryTriggered_ordinal(t *testing.T) {
	c := validOrdinal() // 4 级，min_level 2
	tests := []struct {
		name  string
		probs map[string]float64
		want  bool
	}{
		{"最高概率在触发等级以上", map[string]float64{"0": 0.1, "1": 0.1, "2": 0.2, "3": 0.6}, true},
		{"最高概率恰为触发等级", map[string]float64{"0": 0.1, "1": 0.2, "2": 0.6, "3": 0.1}, true},
		{"最高概率低于触发等级", map[string]float64{"0": 0.1, "1": 0.6, "2": 0.2, "3": 0.1}, false},
		{"并列取较高等级：并列的 1 与 2 取 2，触发", map[string]float64{"0": 0.1, "1": 0.4, "2": 0.4, "3": 0.1}, true},
		{"并列取较高等级：并列的 0 与 1 取 1，不触发", map[string]float64{"0": 0.45, "1": 0.45, "2": 0.05, "3": 0.05}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Triggered(ordinalResult(4, tt.probs))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCategoryTriggered_异常结果返回错误(t *testing.T) {
	good4 := map[string]float64{"0": 0.25, "1": 0.25, "2": 0.25, "3": 0.25}
	tests := []struct {
		name    string
		c       risk.Category
		r       domain.StandardResult
		wantErr error
	}{
		{"类型与分类不符", validBinary(), categoricalResult("a", nil), risk.ErrResultMismatch},
		{"binary 缺少载荷", validBinary(), domain.StandardResult{Kind: domain.KindBinary}, risk.ErrResultMismatch},
		{"binary 概率为 NaN", validBinary(), binaryResult(math.NaN()), risk.ErrMalformedDistribution},
		{"binary 概率大于 1", validBinary(), binaryResult(1.5), risk.ErrMalformedDistribution},
		{"categorical 缺少载荷", validCategorical(), domain.StandardResult{Kind: domain.KindCategorical}, risk.ErrResultMismatch},
		{"categorical 选中值不在选项内", validCategorical(), categoricalResult("ghost", map[string]float64{"safe": 1}), risk.ErrResultMismatch},
		{"categorical 概率和超出容差", validCategorical(), categoricalResult("scam", map[string]float64{"safe": 0.5, "scam": 0.6}), risk.ErrMalformedDistribution},
		{"ordinal 缺少载荷", validOrdinal(), domain.StandardResult{Kind: domain.KindOrdinal}, risk.ErrResultMismatch},
		{"ordinal 等级数与分类不一致", validOrdinal(), ordinalResult(3, map[string]float64{"0": 0.3, "1": 0.3, "2": 0.4}), risk.ErrResultMismatch},
		{"ordinal 概率和超出容差", validOrdinal(), ordinalResult(4, map[string]float64{"0": 0.5, "1": 0.5, "2": 0.5, "3": 0.5}), risk.ErrMalformedDistribution},
		{"ordinal 缺少等级键", validOrdinal(), ordinalResult(4, map[string]float64{"0": 0.5, "1": 0.5}), risk.ErrMalformedDistribution},
		{"ordinal 概率和略偏但在容差内仍可判定", validOrdinal(), ordinalResult(4, good4), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.c.Triggered(tt.r)
			if tt.wantErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}

	t.Run("没有回填映射", func(t *testing.T) {
		c := validBinary()
		c.Backfill = nil
		_, err := c.Triggered(binaryResult(0.9))
		assert.Error(t, err)
	})
}

func TestValueStandard(t *testing.T) {
	assert.Equal(t, domain.StandardValue{Kind: domain.KindBinary, Probability: 0.25},
		risk.Value{Probability: fp(0.25)}.Standard(domain.KindBinary))
	assert.Equal(t, domain.StandardValue{Kind: domain.KindCategorical, Selected: true},
		risk.Value{Selected: true}.Standard(domain.KindCategorical))
	assert.Equal(t, domain.StandardValue{Kind: domain.KindOrdinal, Level: 3},
		risk.Value{Level: ip(3)}.Standard(domain.KindOrdinal))
}
