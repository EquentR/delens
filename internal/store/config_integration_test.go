//go:build integration

package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func codesOf(cats []risk.Category) []string {
	var out []string
	for _, c := range cats {
		out = append(out, c.Code)
	}
	return out
}

func TestConfigStore_Apply写入全部三类配置并只发一次通知(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	next, none := listenAll(t, s)

	sum, err := cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, sum.Version)
	assert.Equal(t, 2, sum.Rules.Changed)
	assert.Equal(t, 3, sum.Categories.Changed)
	assert.Equal(t, 2, sum.Profiles.Changed)

	ch := next()
	assert.Equal(t, "config", ch.Scope)
	assert.EqualValues(t, 1, ch.Version)
	assert.True(t, none(), "一次导入只发一次通知")

	st, err := cfg.Load(ctx(t))
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.Version)
	assert.Empty(t, st.Warnings)
	assert.ElementsMatch(t, sampleConfig().Rules, st.Config.Rules)
	assert.ElementsMatch(t, sampleConfig().Categories, st.Config.Categories)
	assert.ElementsMatch(t, sampleConfig().Profiles, st.Config.Profiles)

	// 重复导入同一内容：没有实际变更。
	sum, err = cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Rules.Changed)
	assert.Equal(t, 0, sum.Categories.Changed)
	assert.Equal(t, 0, sum.Profiles.Changed)
}

func TestConfigStore_默认按key合并_不删除未出现的配置(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	_, err := cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)

	// 第二个文件只含一个分类的修改与一条新规则。
	upd := sampleBinary()
	upd.Priority = 77
	_, err = cfg.Apply(ctx(t), store.ConfigSet{
		Rules:      []rules.Definition{{ID: "kw-new", Kind: rules.KindKeyword, Pattern: "新词", Enabled: true}},
		Categories: []risk.Category{upd},
	}, store.ApplyOptions{})
	require.NoError(t, err)

	st, err := cfg.Load(ctx(t))
	require.NoError(t, err)
	assert.Len(t, st.Config.Rules, 3, "原有规则保留")
	assert.ElementsMatch(t, []string{"fraud_risk", "severity", "topic_class"}, codesOf(st.Config.Categories))
	assert.Len(t, st.Config.Profiles, 2)
	for _, c := range st.Config.Categories {
		if c.Code == "fraud_risk" {
			assert.Equal(t, 77, c.Priority)
		}
	}
}

func TestConfigStore_Prune整体替换所选各节_未选的节不受影响(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	_, err := cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)

	sum, err := cfg.Apply(ctx(t), store.ConfigSet{
		Rules:      sampleRules()[:1],
		Categories: []risk.Category{sampleBinary()},
	}, store.ApplyOptions{PruneRules: true, PruneCategories: true})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Rules.Deleted)
	assert.Equal(t, 2, sum.Categories.Deleted)
	assert.Equal(t, 0, sum.Profiles.Deleted)

	st, err := cfg.Load(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, sampleRules()[:1], st.Config.Rules)
	assert.Equal(t, []string{"fraud_risk"}, codesOf(st.Config.Categories))
	assert.Len(t, st.Config.Profiles, 2, "未请求清理问题档案节，保持不变")

	// 显式给出空节并 Prune：清空该节。
	_, err = cfg.Apply(ctx(t), store.ConfigSet{Profiles: []risk.Profile{}}, store.ApplyOptions{PruneProfiles: true})
	require.NoError(t, err)
	st, err = cfg.Load(ctx(t))
	require.NoError(t, err)
	assert.Empty(t, st.Config.Profiles)
	assert.Len(t, st.Config.Rules, 1)
}

func TestConfigStore_校验失败时不写入任何内容并列出全部问题(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	_, err := cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)
	before, err := cfg.Export(ctx(t))
	require.NoError(t, err)
	next, none := listenAll(t, s)
	_ = next

	badCat := sampleCategorical()
	badCat.Inject = true
	badCat.Criteria = ""
	bad := store.ConfigSet{
		Rules: []rules.Definition{
			{ID: "kw-fresh", Kind: rules.KindKeyword, Pattern: "新增合法规则", Enabled: true},
			{ID: "re-bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true},
		},
		Categories: []risk.Category{badCat},
		Profiles:   []risk.Profile{{Protocol: "nope", QuestionID: "q", Kind: "binary", Safe: risk.Value{Probability: fp(0)}}},
	}
	_, err = cfg.Apply(ctx(t), bad, store.ApplyOptions{PruneRules: true, PruneCategories: true, PruneProfiles: true})
	var verr *store.ConfigValidationError
	require.ErrorAs(t, err, &verr)
	assert.Len(t, verr.RuleErrors, 1)
	assert.Len(t, verr.Categories.Excluded, 1)
	assert.Len(t, verr.Profiles.Excluded, 1)

	after, err := cfg.Export(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, before, after, "校验失败：库内容与版本都不变")
	assert.True(t, none())
}

// 校验通过但事务中途失败（这里让问题档案表暂时不可写）：先前写入的规则与分类必须一并回滚。
func TestConfigStore_事务中途失败时全部回滚(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	_, err := cfg.Apply(ctx(t), store.ConfigSet{Rules: sampleRules()[:1], Categories: []risk.Category{sampleBinary()}}, store.ApplyOptions{})
	require.NoError(t, err)
	before, err := cfg.Export(ctx(t))
	require.NoError(t, err)
	_, none := listenAll(t, s)

	require.NoError(t, s.DB.Exec(`ALTER TABLE question_profiles RENAME TO question_profiles_offline`).Error)
	_, err = cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{PruneRules: true, PruneCategories: true})
	require.Error(t, err)
	require.NoError(t, s.DB.Exec(`ALTER TABLE question_profiles_offline RENAME TO question_profiles`).Error)

	after, err := cfg.Export(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, before, after, "规则、分类、版本均已回滚，没有部分写入")
	assert.True(t, none(), "回滚的事务不投递通知")
}

func TestConfigStore_Export往返无损且顺序稳定(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)

	empty, err := cfg.Export(ctx(t))
	require.NoError(t, err)
	assert.EqualValues(t, 0, empty.Version)
	assert.Empty(t, empty.Config.Rules)

	_, err = cfg.Apply(ctx(t), sampleConfig(), store.ApplyOptions{})
	require.NoError(t, err)
	exp, err := cfg.Export(ctx(t))
	require.NoError(t, err)

	assert.Equal(t, []string{"fraud_risk", "severity", "topic_class"}, codesOf(exp.Config.Categories), "分类按 code 升序")
	assert.Equal(t, []string{"allow-1", "kw-1"}, []string{exp.Config.Rules[0].ID, exp.Config.Rules[1].ID})
	assert.Equal(t, []string{"caller_q3", "caller_q1"}, []string{exp.Config.Profiles[0].QuestionID, exp.Config.Profiles[1].QuestionID}, "档案按协议升序")

	// 导出内容再导入另一个库，得到完全相同的配置。
	s2 := storetest.NewMigratedStore(t)
	cfg2 := store.NewConfigStore(s2)
	_, err = cfg2.Apply(ctx(t), exp.Config, store.ApplyOptions{})
	require.NoError(t, err)
	exp2, err := cfg2.Export(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, exp.Config, exp2.Config)
}

func TestConfigStore_并发导入被串行化且各自完整(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)

	errs := make(chan error, 2)
	for _, c := range []risk.Category{sampleBinary(), sampleCategorical()} {
		go func() {
			_, err := cfg.Apply(ctx(t), store.ConfigSet{Categories: []risk.Category{c}}, store.ApplyOptions{})
			errs <- err
		}()
	}
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)

	st, err := cfg.Load(ctx(t))
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.Version)
	assert.Len(t, st.Config.Categories, 2)
}

func TestSettingsStore_盲测采样率读写通知与校验(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	ss := store.NewSettingsStore(s)
	next, none := listenAll(t, s)

	rate, err := ss.GetBlindSampleRate(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, 0.0, rate)

	_, err = ss.SetBlindSampleRate(ctx(t), 1.5)
	require.ErrorIs(t, err, store.ErrInvalidSampleRate)
	assert.True(t, none())

	ver, err := ss.SetBlindSampleRate(ctx(t), 0.25)
	require.NoError(t, err)
	assert.EqualValues(t, 1, ver)

	ch := next()
	assert.Equal(t, "settings", ch.Scope)
	assert.EqualValues(t, 1, ch.Version)

	got, err := ss.GetBlindSampleRate(ctx(t))
	require.NoError(t, err)
	assert.InDelta(t, 0.25, got, 1e-9)
}
