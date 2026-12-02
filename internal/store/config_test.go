package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/store"
)

func TestValidateConfig_合法配置通过(t *testing.T) {
	assert.Nil(t, store.ValidateConfig(sampleConfig()))
	assert.Nil(t, store.ValidateConfig(store.ConfigSet{}), "空配置合法")
}

func TestValidateConfig_一次性列出规则分类与档案的全部问题(t *testing.T) {
	noCriteria := sampleBinary()
	noCriteria.Inject = true
	noCriteria.Criteria = ""
	dup := sampleCategorical()
	dup2 := sampleCategorical() // code 重复：两个都被拒绝

	set := store.ConfigSet{
		Rules: []rules.Definition{
			{ID: "re-bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true},
			{ID: "kw-ok", Kind: rules.KindKeyword, Pattern: "x", Enabled: true},
		},
		Categories: []risk.Category{noCriteria, dup, dup2, sampleOrdinal()},
		Profiles: []risk.Profile{
			sampleProfile(),
			{Protocol: "nope", QuestionID: "q9", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp(0)}},
		},
	}
	err := store.ValidateConfig(set)
	require.NotNil(t, err)

	assert.Len(t, err.RuleErrors, 1)
	var excluded []string
	for _, ex := range err.Categories.Excluded {
		excluded = append(excluded, ex.Key)
	}
	assert.ElementsMatch(t, []string{"fraud_risk", "topic_class", "topic_class"}, excluded)
	assert.Len(t, err.Profiles.Excluded, 1)

	problems := err.Problems()
	text := err.Error()
	assert.GreaterOrEqual(t, len(problems), 5)
	for _, want := range []string{"re-bad", "fraud_risk", "topic_class", string(risk.CodeCategoryCriteriaEmpty),
		string(risk.CodeCategoryCodeDuplicate), "nope/q9", string(risk.CodeProfileProtocolInvalid)} {
		assert.Contains(t, text, want)
	}
	// 位置按输入顺序，从 1 开始，便于在文件中定位。
	assert.Contains(t, text, "第 1 项")
}

func TestValidateConfig_问题档案冲突被拒绝(t *testing.T) {
	a, b := sampleProfile(), sampleProfile()
	b.Safe = risk.Value{Probability: fp(0.5)}
	err := store.ValidateConfig(store.ConfigSet{Profiles: []risk.Profile{a, b}})
	require.NotNil(t, err)
	assert.Contains(t, err.Error(), string(risk.CodeProfileConflict))
}

func TestValidateConfig_盲测采样率范围校验(t *testing.T) {
	assert.Nil(t, store.ValidateConfig(store.ConfigSet{BlindSampleRate: fp(0.25)}))
	err := store.ValidateConfig(store.ConfigSet{BlindSampleRate: fp(1.5)})
	require.NotNil(t, err)
	assert.Contains(t, err.Error(), "blind_sample_rate")
}
