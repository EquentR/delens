package systemone_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 入映射（TASK-12）：在最小形状校验之外，概率容差、分布完整性、选项顺序、score 语义。
// 请求为 mixedBody：n=noul、c=choice{angry,calm}、s=score[低,中,高]。

func mixedAnswer(req *domain.ParsedRequest, i int, raw string) (domain.Question, adapter.Answer) {
	q := req.Questions[i]
	return q, adapter.Answer{Index: i, QuestionID: q.ID, Raw: json.RawMessage(raw)}
}

func TestToStandard_概率容差(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	t.Run("choice 概率和在 1e-3 容差内被接受，且按上游原值保留", func(t *testing.T) {
		q, ans := mixedAnswer(req, 1, `{"type":"choice","choice":"calm","confidence":0.7,"probabilities":{"angry":0.2,"calm":0.8004}}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, map[string]float64{"angry": 0.2, "calm": 0.8004}, res.Categorical.Probabilities)
	})
	t.Run("score 概率和在容差内被接受", func(t *testing.T) {
		q, ans := mixedAnswer(req, 2, `{"type":"score","score":1.7,"confidence":0.5,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.7995}}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, 0.7995, res.Ordinal.Probabilities["2"])
	})

	bad := []struct {
		name string
		i    int
		raw  string
	}{
		{"choice 概率和偏小超出容差", 1, `{"type":"choice","choice":"calm","confidence":0.7,"probabilities":{"angry":0.2,"calm":0.5}}`},
		{"choice 概率和偏大超出容差", 1, `{"type":"choice","choice":"calm","confidence":0.7,"probabilities":{"angry":0.6,"calm":0.8}}`},
		{"score 概率和偏小超出容差", 2, `{"type":"score","score":1,"confidence":0.5,"probabilities":{"0":0.1,"1":0.1,"2":0.1}}`},
		{"score 概率和偏大超出容差", 2, `{"type":"score","score":1,"confidence":0.5,"probabilities":{"0":0.5,"1":0.5,"2":0.5}}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			q, ans := mixedAnswer(req, tc.i, tc.raw)
			_, err := a.ToStandard(req, q, ans)
			require.ErrorIs(t, err, adapter.ErrMalformedAnswer)
			assert.True(t, errors.Is(err, domain.ErrMalformedDistribution), "应同时能识别为分布格式异常：%v", err)
		})
	}
}

func TestToStandard_异常信息不泄露选项与原文(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	q, ans := mixedAnswer(req, 1, `{"type":"choice","choice":"秘密选项","confidence":0.7,"probabilities":{"angry":0.2,"calm":0.8}}`)
	_, err := a.ToStandard(req, q, ans)
	require.ErrorIs(t, err, adapter.ErrMalformedAnswer)
	assert.NotContains(t, err.Error(), "秘密选项")
}

func TestToStandard_choice选项顺序与无序标记(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, request(`"s"`, `{"c":{"type":"choice","criteria":{"z":"末","a":"首","m":"中"}}}`))
	q, ans := mixedAnswer(req, 0, `{"type":"choice","choice":"a","confidence":0.9,"probabilities":{"a":0.6,"m":0.3,"z":0.1}}`)
	res, err := a.ToStandard(req, q, ans)
	require.NoError(t, err)
	// sourceChoices 按请求书写顺序（z,a,m）而不是字典序；对象式协议无序，OriginalIndex 为 nil。
	assert.Equal(t, []domain.SourceChoice{{Value: "z"}, {Value: "a"}, {Value: "m"}}, res.Categorical.SourceChoices)
}

func TestToStandard_score语义是加权期望且分布是权威(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)

	t.Run("上游报告的 score 原值被保留，语义为期望值", func(t *testing.T) {
		q, ans := mixedAnswer(req, 2, `{"type":"score","score":1.7,"confidence":0.55,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.InDelta(t, 1.7, res.Ordinal.SelectedScore, 1e-12)
		assert.Equal(t, domain.ScoreExpectedValue, res.Ordinal.SourceScoreSemantics)
		assert.Equal(t, 3, res.Ordinal.LevelCount)
		// 选中等级由分布导出：并列取较高。
		probs, err := domain.LevelProbabilities(res.Ordinal.Probabilities, res.Ordinal.LevelCount)
		require.NoError(t, err)
		assert.Equal(t, 2, domain.Argmax(probs))
	})
	t.Run("与分布不一致的 score 原值不被改写也不被拒绝（I-06：不对上游取整行为作假设）", func(t *testing.T) {
		q, ans := mixedAnswer(req, 2, `{"type":"score","score":0.5,"confidence":0.55,"legend":{"0":"低","1":"中","2":"高"},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, 0.5, res.Ordinal.SelectedScore)
	})
	t.Run("legend 缺失时回退到请求中的等级描述", func(t *testing.T) {
		q, ans := mixedAnswer(req, 2, `{"type":"score","score":1,"confidence":0.5,"probabilities":{"0":0.2,"1":0.6,"2":0.2}}`)
		res, err := a.ToStandard(req, q, ans)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"0": "低", "1": "中", "2": "高"}, res.Ordinal.LevelLabels)
	})
}

func TestToStandard_等级数与键不一致(t *testing.T) {
	a := newAdapter()
	req := mustParse(t, mixedBody)
	bad := []struct {
		name string
		raw  string
	}{
		{"运行时等级数少于请求", `{"type":"score","score":0,"confidence":1,"probabilities":{"0":0.5,"1":0.5}}`},
		{"运行时等级数多于请求", `{"type":"score","score":0,"confidence":1,"probabilities":{"0":0.25,"1":0.25,"2":0.25,"3":0.25}}`},
		{"等级键写法不规范", `{"type":"score","score":0,"confidence":1,"probabilities":{"0":0.5,"1":0.25,"02":0.25}}`},
		{"概率项为负", `{"type":"score","score":0,"confidence":1,"probabilities":{"0":-0.5,"1":1,"2":0.5}}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			q, ans := mixedAnswer(req, 2, tc.raw)
			_, err := a.ToStandard(req, q, ans)
			assert.ErrorIs(t, err, adapter.ErrMalformedAnswer)
		})
	}
}
