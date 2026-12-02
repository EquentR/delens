package snapshot_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
)

func kw(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindKeyword, Pattern: pattern, Enabled: true}
}

func fp(f float64) *float64 { return &f }

// binaryCategory 返回一个合法的 binary 分类。
func binaryCategory(code string, priority int) risk.Category {
	return risk.Category{
		Code: code, Name: "名称-" + code, Criteria: "判定标准", Enabled: true, Priority: priority,
		Degrade: risk.DegradeClose, Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: fp(0.8)},
			Target:   risk.Selector{ID: "caller_q1"},
			HighRisk: risk.Value{Probability: fp(1)},
			Safe:     risk.Value{Probability: fp(0)},
		},
	}
}

func binaryProfile(id string, safe float64) risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolSystemOne, QuestionID: id, Kind: domain.KindBinary,
		Safe: risk.Value{Probability: fp(safe)},
	}
}

func rulesOnly(defs ...rules.Definition) snapshot.Input { return snapshot.Input{Rules: defs} }

func TestHolder_初始无可用快照(t *testing.T) {
	var h snapshot.Holder
	assert.Nil(t, h.Load())
	assert.False(t, h.Ready())
}

func TestHolder_快照携带被排除项的告警(t *testing.T) {
	// 非法分类被排除时，快照应携带可供管理界面展示的告警（可观察性修复：
	// 此前告警只进服务日志，UI 的 snapshot.warnings 永远为空）。
	var h snapshot.Holder
	bad := binaryCategory("bad_cat", 1)
	bad.Kind = "bogus" // 非法类型 → 被排除
	res := h.TryReplace(1, snapshot.Input{Rules: []rules.Definition{kw("k1", "alpha")}, Categories: []risk.Category{bad}})
	require.False(t, res.Failed())

	snap := h.Load()
	require.NotNil(t, snap)
	require.NotEmpty(t, snap.Warnings, "被排除的分类应产生快照告警")
	assert.Contains(t, snap.Warnings[0], "bad_cat")
}

func TestHolder_加载阶段告警并入快照(t *testing.T) {
	// 加载阶段的跳过告警（数据库行无法解析）经 extraWarnings 并入快照 Warnings，
	// 与构建阶段排除项并存（code-review 第二轮发现通路缺口）。
	var h snapshot.Holder
	res := h.TryReplace(1, rulesOnly(kw("k1", "alpha")), "配置行无法解析，已跳过：第 3 行分类")
	require.False(t, res.Failed())
	snap := h.Load()
	require.NotNil(t, snap)
	require.Len(t, snap.Warnings, 1)
	assert.Contains(t, snap.Warnings[0], "无法解析")
}

func TestHolder_有效候选替换成功(t *testing.T) {
	var h snapshot.Holder
	res := h.TryReplace(1, rulesOnly(kw("k1", "alpha")))
	require.False(t, res.Failed())

	snap := h.Load()
	require.NotNil(t, snap)
	assert.True(t, h.Ready())
	assert.EqualValues(t, 1, snap.Version)
	assert.False(t, snap.BuiltAt.IsZero())
	assert.True(t, snap.Match("alpha").Hit)
}

func TestHolder_非法候选不替换且保持旧快照(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, rulesOnly(kw("k1", "alpha"))).Failed())
	before := h.Load()

	res := h.TryReplace(2, rulesOnly(
		kw("k1", "alpha"),
		rules.Definition{ID: "bad", Kind: rules.KindRegex, Pattern: `(unclosed`, Enabled: true},
	))
	require.True(t, res.Failed())
	require.NotEmpty(t, res.RuleErrors)

	after := h.Load()
	assert.Same(t, before, after, "失败的更新不得替换当前快照")
	assert.EqualValues(t, 1, after.Version)
	assert.True(t, after.Match("alpha").Hit)
}

func TestHolder_首次候选非法时仍无快照(t *testing.T) {
	var h snapshot.Holder
	res := h.TryReplace(1, rulesOnly(rules.Definition{ID: "bad", Kind: "magic", Pattern: "x", Enabled: true}))
	require.True(t, res.Failed())
	assert.Nil(t, h.Load())
	assert.False(t, h.Ready())
}

func TestHolder_已取得的快照不受后续替换影响(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, rulesOnly(kw("k1", "alpha"))).Failed())
	old := h.Load()

	require.False(t, h.TryReplace(2, rulesOnly(kw("k2", "beta"))).Failed())

	// 持有旧快照的请求继续使用旧规则。
	assert.True(t, old.Match("alpha").Hit)
	assert.False(t, old.Match("beta").Hit)
	assert.True(t, h.Load().Match("beta").Hit)
}

func TestHolder_并发读取与替换(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, rulesOnly(kw("k", "alpha"))).Failed())

	var (
		wg      sync.WaitGroup
		stop    atomic.Bool
		version atomic.Int64
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				snap := h.Load()
				if snap == nil || !snap.Match("alpha beta").Hit {
					t.Error("读取到不一致的快照")
					return
				}
				_ = snap.Categories().Len()
				_, _ = snap.SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q", Kind: domain.KindBinary})
			}
		}()
	}
	for v := int64(2); v < 200; v++ {
		pattern := "alpha"
		if v%2 == 0 {
			pattern = "beta"
		}
		in := rulesOnly(kw("k", pattern))
		in.Categories = []risk.Category{binaryCategory("fraud_risk", 1)}
		in.Profiles = []risk.Profile{binaryProfile("q", 0)}
		require.False(t, h.TryReplace(v, in).Failed())
		version.Store(v)
	}
	stop.Store(true)
	wg.Wait()
	assert.EqualValues(t, 199, h.Load().Version)
}

func TestSnapshot_Match返回带命中信息的结果(t *testing.T) {
	var h snapshot.Holder
	d := kw("k1", "alpha")
	d.CategoryCode = "cat_a"
	require.False(t, h.TryReplace(1, rulesOnly(d)).Failed())

	var res snapshot.MatchResult = h.Load().Match("an ALPHA here")
	assert.True(t, res.Hit)
	assert.Equal(t, []string{"k1"}, res.RuleIDs)
	assert.Equal(t, []string{"cat_a"}, res.CategoryCodes)
}

func TestSnapshot_同时包含规则分类索引与问题档案(t *testing.T) {
	var h snapshot.Holder
	in := snapshot.Input{
		Rules:      []rules.Definition{kw("k1", "alpha")},
		Categories: []risk.Category{binaryCategory("low_pri", 1), binaryCategory("high_pri", 9)},
		Profiles:   []risk.Profile{binaryProfile("caller_q1", 0.05)},
	}
	res := h.TryReplace(7, in)
	require.False(t, res.Failed())
	assert.True(t, res.Categories.OK())
	assert.True(t, res.Profiles.OK())

	snap := h.Load()
	// 分类索引按优先级排序，供注入使用。
	var snapIndex snapshot.Index = snap.Categories()
	var codes []string
	for _, c := range snapIndex.Enabled() {
		codes = append(codes, c.Code)
	}
	assert.Equal(t, []string{"high_pri", "low_pri"}, codes)

	// 安全值经问题档案取得，签名与 adapter.SafeValues 一致。
	v, ok := snap.SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "caller_q1", Kind: domain.KindBinary})
	require.True(t, ok)
	assert.InDelta(t, 0.05, v.Probability, 1e-9)
	_, ok = snap.SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "other", Kind: domain.KindBinary})
	assert.False(t, ok, "没有档案的问题不应有安全值")
}

func TestHolder_非法分类被排除并报告_其余分类与规则继续生效(t *testing.T) {
	var h snapshot.Holder
	bad := binaryCategory("bad_cat", 5)
	bad.Inject = true
	bad.Criteria = "" // 参与注入但缺少判定标准
	in := snapshot.Input{
		Rules:         []rules.Definition{kw("k1", "alpha")},
		Categories:    []risk.Category{binaryCategory("good_cat", 1), bad},
		Profiles:      []risk.Profile{binaryProfile("q1", 0), {Protocol: "nope", QuestionID: "q2", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp(0)}}},
		InjectionMode: domain.InjectionModeReplace,
	}
	res := h.TryReplace(3, in)
	require.False(t, res.Failed(), "分类被排除不阻止快照替换（规格 §4.1）")

	require.Len(t, res.Categories.Excluded, 1)
	assert.Equal(t, "bad_cat", res.Categories.Excluded[0].Key)
	require.Len(t, res.Profiles.Excluded, 1)

	snap := h.Load()
	require.NotNil(t, snap)
	assert.Equal(t, domain.InjectionModeReplace, snap.InjectionMode())
	_, ok := snap.Categories().Get("bad_cat")
	assert.False(t, ok)
	_, ok = snap.Categories().Get("good_cat")
	assert.True(t, ok)
	assert.True(t, snap.Match("alpha").Hit)
}

func TestHolder_规则非法时分类也不替换(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, snapshot.Input{
		Rules:      []rules.Definition{kw("k1", "alpha")},
		Categories: []risk.Category{binaryCategory("old_cat", 1)},
	}).Failed())
	before := h.Load()

	res := h.TryReplace(2, snapshot.Input{
		Rules:      []rules.Definition{{ID: "bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true}},
		Categories: []risk.Category{binaryCategory("new_cat", 1)},
		Profiles:   []risk.Profile{binaryProfile("q1", 0)},
	})
	require.True(t, res.Failed())

	// G5：任何一方失败整体不替换，不会出现“新分类 + 旧规则”的半新半旧状态。
	assert.Same(t, before, h.Load())
	_, ok := h.Load().Categories().Get("new_cat")
	assert.False(t, ok)
	_, ok = h.Load().Categories().Get("old_cat")
	assert.True(t, ok)
}

func TestSnapshot_零值字段安全可读(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, rulesOnly()).Failed())
	snap := h.Load()
	assert.Equal(t, 0, snap.Categories().Len())
	_, ok := snap.SafeValues().SafeValue(domain.ProtocolDecisions, domain.Question{ID: "q", Kind: domain.KindOrdinal})
	assert.False(t, ok)
}

func TestSnapshot_构建后修改入参不影响快照(t *testing.T) {
	var h snapshot.Holder
	cats := []risk.Category{binaryCategory("fraud_risk", 1)}
	profs := []risk.Profile{binaryProfile("q1", 0)}
	require.False(t, h.TryReplace(1, snapshot.Input{Categories: cats, Profiles: profs}).Failed())

	cats[0].Name = "被篡改"
	cats[0].Backfill.Target.ID = "tampered"
	profs[0].QuestionID = "tampered"

	c, ok := h.Load().Categories().Get("fraud_risk")
	require.True(t, ok)
	assert.Equal(t, "名称-fraud_risk", c.Name)
	assert.Equal(t, "caller_q1", c.Backfill.Target.ID)
	_, ok = h.Load().SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
	assert.True(t, ok)
}

func TestSnapshot_盲测采样率默认零且越界归一化(t *testing.T) {
	var h snapshot.Holder
	require.False(t, h.TryReplace(1, snapshot.Input{BlindSampleRate: 0.25}).Failed())
	assert.Equal(t, 0.25, h.Load().BlindSampleRate())

	require.False(t, h.TryReplace(2, snapshot.Input{BlindSampleRate: -0.5}).Failed())
	assert.Equal(t, 0.0, h.Load().BlindSampleRate())

	require.False(t, h.TryReplace(3, snapshot.Input{BlindSampleRate: 1.5}).Failed())
	assert.Equal(t, 0.0, h.Load().BlindSampleRate())
}
