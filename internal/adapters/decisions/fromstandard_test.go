package decisions_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/domain"
)

// 出映射（FromStandard）：StandardResult → Decisions 答案。请求为 mixedBody：
// 0=predicate p、1=choice c{a,b}、2=score s[低,中,高]、3=未命名 predicate、4=布尔 choice yn。

func f64(v float64) *float64 { return &v }

func TestFromStandard_binary丢弃置信度并保留name(t *testing.T) {
	req := mustParse(t, mixedBody)
	res := domain.StandardResult{
		Kind: domain.KindBinary,
		// 假想的带置信度的源：predicate 答案没有 confidence 字段，出映射必须丢弃。
		Binary: &domain.BinaryResult{Probability: 0.3, Confidence: f64(0.85), SourceType: "noul"},
	}
	ans, err := decisions.FromStandard(req, req.Questions[0], res)
	require.NoError(t, err)
	assert.Equal(t, 0, ans.Index)
	assert.Equal(t, "p", ans.QuestionID)
	assert.Equal(t, `{"type":"predicate","name":"p","probability":0.3}`, string(ans.Raw))

	ans, err = decisions.FromStandard(req, req.Questions[3], res)
	require.NoError(t, err)
	assert.Equal(t, `{"type":"predicate","name":null,"probability":0.3}`, string(ans.Raw), "未命名问题的 name 为 null")
}

func TestFromStandard_categorical(t *testing.T) {
	req := mustParse(t, mixedBody)
	base := func() domain.StandardResult {
		return domain.StandardResult{
			Kind: domain.KindCategorical,
			Categorical: &domain.CategoricalResult{
				SelectedValue: "b",
				Probabilities: map[string]float64{"b": 0.6, "a": 0.4},
				Confidence:    f64(0.7),
			},
		}
	}

	t.Run("数组按请求中的选项顺序输出，概率与置信度原样保留", func(t *testing.T) {
		ans, err := decisions.FromStandard(req, req.Questions[1], base())
		require.NoError(t, err)
		assert.Equal(t, `{"type":"choice","name":"c","choice":"b","confidence":0.7,`+
			`"probabilities":[{"value":"a","probability":0.4},{"value":"b","probability":0.6}]}`, string(ans.Raw))
	})
	t.Run("字符串来源的 true/false 键映射到布尔选项并恢复布尔类型", func(t *testing.T) {
		r := domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{
			SelectedValue: "false", // 来自 System One：选项是字符串
			Probabilities: map[string]float64{"true": 0.1, "false": 0.9},
			Confidence:    f64(0.5),
		}}
		ans, err := decisions.FromStandard(req, req.Questions[4], r)
		require.NoError(t, err)
		assert.Equal(t, `{"type":"choice","name":"yn","choice":false,"confidence":0.5,`+
			`"probabilities":[{"value":true,"probability":0.1},{"value":false,"probability":0.9}]}`, string(ans.Raw))
	})
	t.Run("布尔来源的选中值同样可用", func(t *testing.T) {
		r := domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{
			SelectedValue: true, Probabilities: map[string]float64{"false": 0.2, "true": 0.8}, Confidence: f64(0.5),
		}}
		ans, err := decisions.FromStandard(req, req.Questions[4], r)
		require.NoError(t, err)
		assert.Contains(t, string(ans.Raw), `"choice":true,`)
	})
	t.Run("置信度缺失时采用 DeLens 约定值 1（Decisions 要求 choice 带 confidence）", func(t *testing.T) {
		r := base()
		r.Categorical.Confidence = nil
		ans, err := decisions.FromStandard(req, req.Questions[1], r)
		require.NoError(t, err)
		assert.Contains(t, string(ans.Raw), `"confidence":1,`)
	})

	bad := []struct {
		name   string
		mutate func(*domain.StandardResult)
	}{
		{"选中值不在选项内", func(r *domain.StandardResult) { r.Categorical.SelectedValue = "z" }},
		{"选中值类型不受支持", func(r *domain.StandardResult) { r.Categorical.SelectedValue = 3 }},
		{"概率键多出选项", func(r *domain.StandardResult) { r.Categorical.Probabilities["z"] = 0 }},
		{"概率键缺少选项", func(r *domain.StandardResult) { r.Categorical.Probabilities = map[string]float64{"a": 1} }},
		{"概率和超出容差", func(r *domain.StandardResult) { r.Categorical.Probabilities["a"] = 0.9 }},
		{"置信度超出 [0,1]", func(r *domain.StandardResult) { r.Categorical.Confidence = f64(2) }},
		{"缺少 categorical 载荷", func(r *domain.StandardResult) { r.Categorical = nil }},
	}
	for _, tc := range bad {
		t.Run("异常/"+tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			_, err := decisions.FromStandard(req, req.Questions[1], r)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
	t.Run("概率和超出容差同时是分布异常", func(t *testing.T) {
		r := base()
		r.Categorical.Probabilities["a"] = 0.9
		_, err := decisions.FromStandard(req, req.Questions[1], r)
		assert.True(t, errors.Is(err, domain.ErrMalformedDistribution))
	})
	t.Run("字符串 true 选项不能渲染到字符串选项之外的题", func(t *testing.T) {
		// 布尔题的选项键是 "true"/"false"；若结果的键是 a/b，则键集合不符。
		_, err := decisions.FromStandard(req, req.Questions[4], base())
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
}

func TestFromStandard_ordinal用分布重算加权期望(t *testing.T) {
	req := mustParse(t, mixedBody)
	q := req.Questions[2]
	base := func() domain.StandardResult {
		return domain.StandardResult{
			Kind: domain.KindOrdinal,
			Ordinal: &domain.OrdinalResult{
				SelectedScore:        2, // 过期的上游原值（假想的"选中等级"）：出映射不得使用它
				Probabilities:        map[string]float64{"0": 0.1, "1": 0.7, "2": 0.2},
				LevelLabels:          map[string]string{"0": "x", "1": "y", "2": "z"},
				Confidence:           f64(0.55),
				LevelCount:           3,
				SourceScoreSemantics: domain.ScoreExpectedValue,
			},
		}
	}

	t.Run("score 是分布的加权期望（可为小数），标签取自请求", func(t *testing.T) {
		ans, err := decisions.FromStandard(req, q, base())
		require.NoError(t, err)
		assert.Equal(t, `{"type":"score","name":"s","score":1.1,"confidence":0.55,"probabilities":[`+
			`{"value":0,"label":"低","probability":0.1},{"value":1,"label":"中","probability":0.7},{"value":2,"label":"高","probability":0.2}]}`,
			string(ans.Raw))
	})
	t.Run("置信度缺失时采用 DeLens 约定值 1", func(t *testing.T) {
		r := base()
		r.Ordinal.Confidence = nil
		ans, err := decisions.FromStandard(req, q, r)
		require.NoError(t, err)
		assert.Contains(t, string(ans.Raw), `"confidence":1,`)
	})

	bad := []struct {
		name   string
		mutate func(*domain.StandardResult)
	}{
		{"等级数少于请求", func(r *domain.StandardResult) {
			r.Ordinal.LevelCount = 2
			r.Ordinal.Probabilities = map[string]float64{"0": 0.5, "1": 0.5}
		}},
		{"等级数多于请求", func(r *domain.StandardResult) {
			r.Ordinal.LevelCount = 4
			r.Ordinal.Probabilities = map[string]float64{"0": 0.25, "1": 0.25, "2": 0.25, "3": 0.25}
		}},
		{"缺少等级键", func(r *domain.StandardResult) {
			r.Ordinal.Probabilities = map[string]float64{"0": 0.5, "1": 0.5, "x": 0}
		}},
		{"概率和超出容差", func(r *domain.StandardResult) { r.Ordinal.Probabilities["2"] = 0.6 }},
		{"置信度为负", func(r *domain.StandardResult) { r.Ordinal.Confidence = f64(-1) }},
		{"缺少 ordinal 载荷", func(r *domain.StandardResult) { r.Ordinal = nil }},
	}
	for _, tc := range bad {
		t.Run("异常/"+tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			_, err := decisions.FromStandard(req, q, r)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}

func TestFromStandard_refusal与类型不符(t *testing.T) {
	req := mustParse(t, mixedBody)

	t.Run("refusal 按问题的 name 渲染，对任意类型的问题都可用", func(t *testing.T) {
		ans, err := decisions.FromStandard(req, req.Questions[2], domain.StandardResult{Refusal: &domain.Refusal{Reason: "内部原因"}})
		require.NoError(t, err)
		assert.Equal(t, `{"type":"refusal","name":"s"}`, string(ans.Raw), "reason 是审计信息，不写入协议答案")

		ans, err = decisions.FromStandard(req, req.Questions[3], domain.StandardResult{Refusal: &domain.Refusal{}})
		require.NoError(t, err)
		assert.Equal(t, `{"type":"refusal","name":null}`, string(ans.Raw))
	})
	t.Run("标准类型与问题类型不符", func(t *testing.T) {
		bin := domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: 0.5}}
		_, err := decisions.FromStandard(req, req.Questions[1], bin)
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
	t.Run("binary 概率超出 [0,1]", func(t *testing.T) {
		r := domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: -0.2}}
		_, err := decisions.FromStandard(req, req.Questions[0], r)
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
	t.Run("题序下标不存在", func(t *testing.T) {
		_, err := decisions.FromStandard(req, domain.Question{ID: "p", Index: 99, SourceType: "predicate"},
			domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: 0.5}})
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
}
