package decisions_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 入映射（TASK-12）：在最小形状校验之外，概率容差、选项顺序与布尔类型、score 语义。
// 请求为 mixedBody：0=predicate p、1=choice c{a,b}、2=score s[低,中,高]、3=未命名 predicate、4=布尔 choice yn。

func answerFor(req *domain.ParsedRequest, i int, raw string) (domain.Question, adapter.Answer) {
	q := req.Questions[i]
	return q, adapter.Answer{Index: i, QuestionID: q.ID, Raw: json.RawMessage(raw)}
}

func TestToStandard_概率容差(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	t.Run("choice 概率和在 1e-3 容差内被接受，且按上游原值保留", func(t *testing.T) {
		q, ans := answerFor(req, 1, `{"type":"choice","name":"c","choice":"a","confidence":0.8,"probabilities":[{"value":"a","probability":0.7004},{"value":"b","probability":0.3}]}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, map[string]float64{"a": 0.7004, "b": 0.3}, res.Categorical.Probabilities)
	})
	t.Run("score 概率和在容差内被接受", func(t *testing.T) {
		q, ans := answerFor(req, 2, `{"type":"score","name":"s","score":1.1,"confidence":0.5,"probabilities":[{"value":0,"label":"低","probability":0.1},{"value":1,"label":"中","probability":0.7},{"value":2,"label":"高","probability":0.2005}]}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, 0.2005, res.Ordinal.Probabilities["2"])
	})

	bad := []struct {
		name string
		i    int
		raw  string
	}{
		{"choice 概率和偏小", 1, `{"type":"choice","name":"c","choice":"a","confidence":0.8,"probabilities":[{"value":"a","probability":0.5},{"value":"b","probability":0.3}]}`},
		{"choice 概率和偏大", 1, `{"type":"choice","name":"c","choice":"a","confidence":0.8,"probabilities":[{"value":"a","probability":0.9},{"value":"b","probability":0.3}]}`},
		{"布尔 choice 概率和超出容差", 4, `{"type":"choice","name":"yn","choice":true,"confidence":0.5,"probabilities":[{"value":true,"probability":0.6},{"value":false,"probability":0.6}]}`},
		{"score 概率和偏小", 2, `{"type":"score","name":"s","score":1,"confidence":0.5,"probabilities":[{"value":0,"label":"低","probability":0.1},{"value":1,"label":"中","probability":0.1},{"value":2,"label":"高","probability":0.1}]}`},
		{"score 概率和偏大", 2, `{"type":"score","name":"s","score":1,"confidence":0.5,"probabilities":[{"value":0,"label":"低","probability":0.5},{"value":1,"label":"中","probability":0.5},{"value":2,"label":"高","probability":0.5}]}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			q, ans := answerFor(req, tc.i, tc.raw)
			_, err := a.ToStandard(req, q, ans)
			require.ErrorIs(t, err, adapter.ErrMalformedAnswer)
			assert.True(t, errors.Is(err, domain.ErrMalformedDistribution), "应同时能识别为分布格式异常：%v", err)
		})
	}
}

func TestToStandard_异常信息不泄露选项与原文(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	q, ans := answerFor(req, 1, `{"type":"choice","name":"c","choice":"秘密选项","confidence":0.8,"probabilities":[{"value":"a","probability":0.7},{"value":"b","probability":0.3}]}`)
	_, err := a.ToStandard(req, q, ans)
	require.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	assert.NotContains(t, err.Error(), "秘密选项")
}

func TestToStandard_布尔类型与选项顺序(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	q, ans := answerFor(req, 4, `{"type":"choice","name":"yn","choice":false,"confidence":0.7,"probabilities":[{"value":false,"probability":0.8},{"value":true,"probability":0.2}]}`)
	res, err := a.ToStandard(req, q, ans)
	require.NoError(t, err)

	// 选中值保持布尔类型；概率键为序列化后的字符串。
	assert.Equal(t, false, res.Categorical.SelectedValue)
	assert.Equal(t, map[string]float64{"true": 0.2, "false": 0.8}, res.Categorical.Probabilities)
	// sourceChoices 以请求中的选项顺序（true,false）为准，而不是答案中概率数组的顺序。
	zero, one := 0, 1
	assert.Equal(t, []domain.SourceChoice{{Value: true, OriginalIndex: &zero}, {Value: false, OriginalIndex: &one}},
		res.Categorical.SourceChoices)
}

func TestToStandard_predicate没有置信度(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	// 即便上游多给了 confidence（与官方 schema 不符），标准层也不采信：I-02 已核实 predicate 无该字段。
	q, ans := answerFor(req, 0, `{"type":"predicate","name":"p","probability":0.95,"confidence":0.4}`)
	res, err := a.ToStandard(req, q, ans)
	require.NoError(t, err)
	assert.Nil(t, res.Binary.Confidence)
	assert.Equal(t, "predicate", res.Binary.SourceType)
}

func TestToStandard_score语义是加权期望且分布是权威(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	officialExample := `{"type":"score","name":"s","score":1.1,"confidence":0.55,"probabilities":[` +
		`{"value":0,"label":"低","probability":0.1},{"value":1,"label":"中","probability":0.7},{"value":2,"label":"高","probability":0.2}]}`

	t.Run("官方示例：score 1.1 是期望值，不是选中等级", func(t *testing.T) {
		q, ans := answerFor(req, 2, officialExample)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.InDelta(t, 1.1, res.Ordinal.SelectedScore, 1e-12)
		assert.Equal(t, domain.ScoreExpectedValue, res.Ordinal.SourceScoreSemantics)
		probs, err := domain.LevelProbabilities(res.Ordinal.Probabilities, res.Ordinal.LevelCount)
		require.NoError(t, err)
		assert.InDelta(t, 1.1, domain.ExpectedValue(probs), 1e-12, "报告值与分布的加权期望一致")
		assert.Equal(t, 1, domain.Argmax(probs), "选中等级由分布导出")
	})
	t.Run("等级标签取自请求，而不是答案里的 label", func(t *testing.T) {
		q, ans := answerFor(req, 2, `{"type":"score","name":"s","score":1.1,"confidence":0.55,"probabilities":[`+
			`{"value":0,"label":"X","probability":0.1},{"value":1,"label":"Y","probability":0.7},{"value":2,"label":"Z","probability":0.2}]}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"0": "低", "1": "中", "2": "高"}, res.Ordinal.LevelLabels)
	})
	t.Run("答案中数组顺序不影响按等级索引的分布", func(t *testing.T) {
		q, ans := answerFor(req, 2, `{"type":"score","name":"s","score":1.1,"confidence":0.55,"probabilities":[`+
			`{"value":2,"label":"高","probability":0.2},{"value":0,"label":"低","probability":0.1},{"value":1,"label":"中","probability":0.7}]}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, map[string]float64{"0": 0.1, "1": 0.7, "2": 0.2}, res.Ordinal.Probabilities)
	})
}

func TestToStandard_等级数与键不一致(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	bad := []struct {
		name string
		raw  string
	}{
		{"运行时等级数少于请求", `{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":0.5},{"value":1,"label":"中","probability":0.5}]}`},
		{"运行时等级数多于请求", `{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"a","probability":0.25},{"value":1,"label":"b","probability":0.25},{"value":2,"label":"c","probability":0.25},{"value":3,"label":"d","probability":0.25}]}`},
		{"等级索引重复", `{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":0.5},{"value":0,"label":"低","probability":0.25},{"value":1,"label":"中","probability":0.25}]}`},
		{"等级索引不是整数", `{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":0.5},{"value":0.5,"label":"中","probability":0.25},{"value":2,"label":"高","probability":0.25}]}`},
		{"概率项为 null", `{"type":"score","name":"s","score":0,"confidence":1,"probabilities":[{"value":0,"label":"低","probability":null},{"value":1,"label":"中","probability":0.5},{"value":2,"label":"高","probability":0.5}]}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			q, ans := answerFor(req, 2, tc.raw)
			_, err := a.ToStandard(req, q, ans)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}
