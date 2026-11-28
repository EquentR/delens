package systemone_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/domain"
)

// 出映射（FromStandard）：StandardResult → System One 答案。请求为 mixedBody：
// n=noul、c=choice{angry,calm}、s=score[低,中,高]。

func f64(v float64) *float64 { return &v }

func TestFromStandard_binary丢弃置信度(t *testing.T) {
	req := mustParse(t, mixedBody)
	res := domain.StandardResult{
		SourceQuestionType: "predicate", Kind: domain.KindBinary,
		// 来自带置信度的源：System One 的 noul 没有 confidence，出映射必须丢弃（ADR-0005 决策 1）。
		Binary: &domain.BinaryResult{Probability: 0.3, Confidence: f64(0.85), SourceType: "predicate"},
	}
	ans, err := systemone.FromStandard(req, req.Questions[0], res)
	require.NoError(t, err)
	assert.Equal(t, 0, ans.Index)
	assert.Equal(t, "n", ans.QuestionID)
	assert.Equal(t, `{"type":"noul","noul":0.3}`, string(ans.Raw))
}

func TestFromStandard_categorical(t *testing.T) {
	req := mustParse(t, mixedBody)
	q := req.Questions[1]
	base := func() domain.StandardResult {
		return domain.StandardResult{
			SourceQuestionType: "choice", Kind: domain.KindCategorical,
			Categorical: &domain.CategoricalResult{
				SelectedValue: "calm",
				Probabilities: map[string]float64{"calm": 0.8, "angry": 0.2}, // map 无序
				Confidence:    f64(0.7),
			},
		}
	}

	t.Run("对象键按请求中的选项顺序输出，概率与置信度原样保留", func(t *testing.T) {
		ans, err := systemone.FromStandard(req, q, base())
		require.NoError(t, err)
		assert.Equal(t, `{"type":"choice","choice":"calm","confidence":0.7,"probabilities":{"angry":0.2,"calm":0.8}}`, string(ans.Raw))
	})
	t.Run("置信度缺失时采用 DeLens 约定值 1（与 Render 一致，不代表模型置信度）", func(t *testing.T) {
		r := base()
		r.Categorical.Confidence = nil
		ans, err := systemone.FromStandard(req, q, r)
		require.NoError(t, err)
		assert.Contains(t, string(ans.Raw), `"confidence":1,`)
	})
	t.Run("布尔来源的选中值按序列化键映射为字符串选项", func(t *testing.T) {
		boolReq := mustParse(t, request(`"s"`, `{"ok":{"type":"choice","criteria":{"true":"是","false":"否"}}}`))
		r := domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{
			SelectedValue: true, Probabilities: map[string]float64{"true": 0.9, "false": 0.1}, Confidence: f64(0.5),
		}}
		ans, err := systemone.FromStandard(boolReq, boolReq.Questions[0], r)
		require.NoError(t, err)
		assert.Equal(t, `{"type":"choice","choice":"true","confidence":0.5,"probabilities":{"true":0.9,"false":0.1}}`, string(ans.Raw))
	})

	bad := []struct {
		name   string
		mutate func(*domain.StandardResult)
	}{
		{"选中值不在选项内", func(r *domain.StandardResult) { r.Categorical.SelectedValue = "excited" }},
		{"选中值类型不受支持", func(r *domain.StandardResult) { r.Categorical.SelectedValue = 3 }},
		{"概率键多出选项", func(r *domain.StandardResult) { r.Categorical.Probabilities["excited"] = 0 }},
		{"概率键缺少选项", func(r *domain.StandardResult) {
			r.Categorical.Probabilities = map[string]float64{"calm": 1}
		}},
		{"概率和超出容差", func(r *domain.StandardResult) { r.Categorical.Probabilities["angry"] = 0.5 }},
		{"置信度超出 [0,1]", func(r *domain.StandardResult) { r.Categorical.Confidence = f64(1.5) }},
		{"缺少 categorical 载荷", func(r *domain.StandardResult) { r.Categorical = nil }},
	}
	for _, tc := range bad {
		t.Run("异常/"+tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			_, err := systemone.FromStandard(req, q, r)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
	t.Run("概率和超出容差同时是分布异常", func(t *testing.T) {
		r := base()
		r.Categorical.Probabilities["angry"] = 0.5
		_, err := systemone.FromStandard(req, q, r)
		assert.True(t, errors.Is(err, domain.ErrMalformedDistribution))
	})
}

func TestFromStandard_ordinal用分布重算加权期望(t *testing.T) {
	req := mustParse(t, mixedBody)
	q := req.Questions[2]
	base := func() domain.StandardResult {
		return domain.StandardResult{
			SourceQuestionType: "score", Kind: domain.KindOrdinal,
			Ordinal: &domain.OrdinalResult{
				SelectedScore:        0.5, // 过期的上游原值：出映射不得使用它
				Probabilities:        map[string]float64{"0": 0.1, "1": 0.1, "2": 0.8},
				LevelLabels:          map[string]string{"0": "other-0", "1": "other-1", "2": "other-2"},
				Confidence:           f64(0.55),
				LevelCount:           3,
				SourceScoreSemantics: domain.ScoreExpectedValue,
			},
		}
	}

	t.Run("score 是分布的加权期望，legend 与键序来自请求", func(t *testing.T) {
		ans, err := systemone.FromStandard(req, q, base())
		require.NoError(t, err)
		assert.Equal(t, `{"type":"score","score":1.7,"confidence":0.55,`+
			`"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}`, string(ans.Raw))
	})
	t.Run("容差内的分布按归一化后的分布计算期望，概率原样输出", func(t *testing.T) {
		r := base()
		r.Ordinal.Probabilities = map[string]float64{"0": 0.2, "1": 0.2, "2": 0.6004}
		ans, err := systemone.FromStandard(req, q, r)
		require.NoError(t, err)
		assert.Contains(t, string(ans.Raw), `"probabilities":{"0":0.2,"1":0.2,"2":0.6004}`)
		// (0.2·1 + 0.6004·2)/1.0004 = 1.4008/1.0004，而不是未归一化的 1.4008。
		var out struct {
			Score float64 `json:"score"`
		}
		require.NoError(t, json.Unmarshal(ans.Raw, &out))
		assert.InDelta(t, 1.4008/1.0004, out.Score, 1e-9)
		assert.Greater(t, 1.4008-1.4008/1.0004, 1e-4, "测试数据应能区分归一化与否")
	})
	t.Run("置信度缺失时采用 DeLens 约定值 1", func(t *testing.T) {
		r := base()
		r.Ordinal.Confidence = nil
		ans, err := systemone.FromStandard(req, q, r)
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
		{"LevelCount 与请求不符但分布恰好 3 项", func(r *domain.StandardResult) { r.Ordinal.LevelCount = 4 }},
		{"缺少等级键", func(r *domain.StandardResult) {
			r.Ordinal.Probabilities = map[string]float64{"0": 0.5, "1": 0.5, "x": 0}
		}},
		{"概率和超出容差", func(r *domain.StandardResult) { r.Ordinal.Probabilities["2"] = 0.5 }},
		{"置信度超出 [0,1]", func(r *domain.StandardResult) { r.Ordinal.Confidence = f64(-0.1) }},
		{"缺少 ordinal 载荷", func(r *domain.StandardResult) { r.Ordinal = nil }},
	}
	for _, tc := range bad {
		t.Run("异常/"+tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			_, err := systemone.FromStandard(req, q, r)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}

func TestFromStandard_类型不符与拒绝(t *testing.T) {
	req := mustParse(t, mixedBody)
	bin := domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: 0.5, SourceType: "noul"}}

	t.Run("标准类型与问题类型不符", func(t *testing.T) {
		_, err := systemone.FromStandard(req, req.Questions[1], bin)
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
	t.Run("System One 没有 refusal 表示", func(t *testing.T) {
		_, err := systemone.FromStandard(req, req.Questions[0], domain.StandardResult{Refusal: &domain.Refusal{}})
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
	t.Run("binary 概率超出 [0,1]", func(t *testing.T) {
		r := domain.StandardResult{Kind: domain.KindBinary, Binary: &domain.BinaryResult{Probability: 1.2}}
		_, err := systemone.FromStandard(req, req.Questions[0], r)
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
	t.Run("题序下标不存在", func(t *testing.T) {
		_, err := systemone.FromStandard(req, domain.Question{ID: "x", Index: 9, SourceType: "noul"}, bin)
		assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	})
}
