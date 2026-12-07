package risk_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

func TestCategoryJSON_黄金形状(t *testing.T) {
	tests := map[string]risk.Category{
		"category_binary.json":      validBinary(),
		"category_categorical.json": validCategorical(),
		"category_ordinal.json":     validOrdinal(),
	}
	for name, c := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(c)
			require.NoError(t, err)
			assert.Equal(t, string(golden(t, name)), string(got))

			var back risk.Category
			require.NoError(t, json.Unmarshal(golden(t, name), &back))
			assert.Equal(t, c, back)
			assert.Empty(t, risk.ValidateCategory(back))
		})
	}
}

func TestProfileJSON_黄金形状(t *testing.T) {
	tests := map[string]risk.Profile{
		"profile_binary.json":  s1Binary(),
		"profile_ordinal.json": s1Ordinal(),
	}
	for name, p := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(p)
			require.NoError(t, err)
			assert.Equal(t, string(golden(t, name)), string(got))

			var back risk.Profile
			require.NoError(t, json.Unmarshal(golden(t, name), &back))
			assert.Equal(t, p, back)
			assert.Empty(t, risk.ValidateProfile(back))
		})
	}
}

func TestAllCodes_每个错误码都有校验用例(t *testing.T) {
	covered := map[risk.Code]bool{
		// 只能在构建阶段产生的错误码，分别由 BuildIndex / BuildProfiles 的测试覆盖。
		risk.CodeCategoryCodeDuplicate: true,
		risk.CodeProfileConflict:       true,
	}
	for _, tt := range categoryCases() {
		covered[tt.code] = true
	}
	for _, tt := range profileCases() {
		covered[tt.code] = true
	}

	all := risk.AllCodes()
	pattern := regexp.MustCompile(`^[a-z][a-z_]+$`)
	seen := map[risk.Code]bool{}
	for _, c := range all {
		assert.Regexp(t, pattern, string(c))
		assert.False(t, seen[c], "错误码重复：%s", c)
		seen[c] = true
		assert.True(t, covered[c], "错误码 %s 没有对应的用例", c)
	}
	assert.Len(t, seen, len(covered), "用例中出现了未登记到 AllCodes 的错误码")
}

// ---- 属性测试：随机合法分类经 JSON 序列化/反序列化往返不变 ----

const letters = "abcdefghijklmnopqrstuvwxyz"

func randCode(r *rand.Rand) string {
	n := 2 + r.Intn(62) // 总长 2..63... 首字符 + 1..62
	b := make([]byte, n)
	b[0] = letters[r.Intn(len(letters))]
	const rest = "abcdefghijklmnopqrstuvwxyz0123456789_"
	for i := 1; i < n; i++ {
		b[i] = rest[r.Intn(len(rest))]
	}
	return string(b)
}

func randText(r *rand.Rand) string {
	pool := []string{"欺诈", "风险", "a<b & c>d", "quote\"s", "换行\n文本", "emoji😀", "plain", "百分%", "\\slash"}
	return pool[r.Intn(len(pool))] + fmt.Sprint(r.Intn(1000))
}

func maybeText(r *rand.Rand) string {
	if r.Intn(2) == 0 {
		return ""
	}
	return randText(r)
}

func randCategory(r *rand.Rand) risk.Category {
	c := risk.Category{
		Code:     randCode(r),
		Name:     randText(r),
		Criteria: randText(r),
		Enabled:  r.Intn(2) == 0,
		Priority: r.Intn(2001) - 1000,
		Degrade:  []risk.DegradePolicy{risk.DegradeOpen, risk.DegradeClose}[r.Intn(2)],
	}
	target := risk.Selector{ID: "q_" + randCode(r)}
	protos := []domain.Protocol{domain.ProtocolSystemOne, domain.ProtocolDecisions}
	pickProtos := func() []domain.Protocol {
		var out []domain.Protocol
		for _, p := range protos {
			if r.Intn(2) == 0 {
				out = append(out, p)
			}
		}
		return out
	}

	switch r.Intn(3) {
	case 0:
		c.Kind = domain.KindBinary
		c.Backfill = &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: fp(float64(r.Intn(1001)) / 1000)},
			Target:   target,
			HighRisk: risk.Value{Probability: fp(r.Float64())},
			Safe:     risk.Value{Probability: fp(r.Float64())},
		}
		for _, p := range pickProtos() {
			if c.Overrides == nil {
				c.Overrides = map[domain.Protocol]risk.Override{}
			}
			c.Overrides[p] = risk.Override{Instructions: randText(r)}
		}
	case 1:
		c.Kind = domain.KindCategorical
		n := 1 + r.Intn(40)
		var keys []any
		for i := 0; i < n; i++ {
			c.Question.Options = append(c.Question.Options, risk.Option{Value: fmt.Sprintf("opt_%d_%d", i, r.Intn(100)), Description: maybeText(r)})
		}
		if r.Intn(2) == 0 {
			c.Question.Options = append(c.Question.Options, risk.Option{Value: true, Description: maybeText(r)})
		}
		if r.Intn(2) == 0 {
			c.Question.Options = append(c.Question.Options, risk.Option{Value: false})
		}
		for _, o := range c.Question.Options {
			keys = append(keys, o.Value)
		}
		pick := func() any { return keys[r.Intn(len(keys))] }
		var trig []any
		seen := map[any]bool{}
		for i := 0; i < 1+r.Intn(len(keys)); i++ {
			if v := pick(); !seen[v] {
				seen[v] = true
				trig = append(trig, v)
			}
		}
		c.Backfill = &risk.Backfill{
			Trigger:  risk.Trigger{Values: trig},
			Target:   target,
			HighRisk: risk.Value{Selected: pick()},
			Safe:     risk.Value{Selected: pick()},
		}
		for _, p := range pickProtos() {
			if c.Overrides == nil {
				c.Overrides = map[domain.Protocol]risk.Override{}
			}
			perm := r.Perm(len(c.Question.Options))
			var opts []risk.Option
			for _, i := range perm {
				opts = append(opts, risk.Option{Value: c.Question.Options[i].Value, Description: maybeText(r)})
			}
			c.Overrides[p] = risk.Override{Instructions: maybeText(r), Options: opts}
		}
	default:
		c.Kind = domain.KindOrdinal
		n := risk.MinOrdinalLevels + r.Intn(risk.MaxOrdinalLevels-risk.MinOrdinalLevels+1)
		for i := 0; i < n; i++ {
			c.Question.Levels = append(c.Question.Levels, risk.Level{Label: randText(r), Description: maybeText(r)})
		}
		c.Backfill = &risk.Backfill{
			Trigger:  risk.Trigger{MinLevel: ip(r.Intn(n))},
			Target:   target,
			HighRisk: risk.Value{Level: ip(r.Intn(n))},
			Safe:     risk.Value{Level: ip(r.Intn(n))},
		}
		for _, p := range pickProtos() {
			if c.Overrides == nil {
				c.Overrides = map[domain.Protocol]risk.Override{}
			}
			var lv []risk.Level
			for i := 0; i < n; i++ {
				lv = append(lv, risk.Level{Label: randText(r), Description: maybeText(r)})
			}
			c.Overrides[p] = risk.Override{Instructions: maybeText(r), Levels: lv}
		}
	}
	// 随机生成同类型（省略 target.kind）或跨类型目标（显式 target.kind）及对应值模板。
	allKinds := []domain.QuestionKind{"", domain.KindBinary, domain.KindCategorical, domain.KindOrdinal}
	tk := allKinds[r.Intn(len(allKinds))]
	c.Backfill.Target.Kind = tk
	effKind := c.EffectiveBackfillTargetKind()
	randVal := func() risk.Value {
		switch effKind {
		case domain.KindBinary:
			return risk.Value{Probability: fp(r.Float64())}
		case domain.KindCategorical:
			switch r.Intn(3) {
			case 0:
				return risk.Value{Selected: true}
			case 1:
				return risk.Value{Selected: false}
			default:
				return risk.Value{Selected: "target_" + randCode(r)}
			}
		default:
			return risk.Value{Level: ip(r.Intn(risk.MaxOrdinalLevels))}
		}
	}
	c.Backfill.HighRisk = randVal()
	c.Backfill.Safe = randVal()
	return c
}

func TestProperty_随机合法分类JSON往返不变(t *testing.T) {
	seed := int64(20261128)
	r := rand.New(rand.NewSource(seed))
	for i := 0; i < 1000; i++ {
		c := randCategory(r)
		require.Empty(t, risk.ValidateCategory(c), "生成器必须只产出合法分类（seed=%d, i=%d）：%+v", seed, i, c)

		data, err := json.Marshal(c)
		require.NoError(t, err)
		var back risk.Category
		require.NoError(t, json.Unmarshal(data, &back), "seed=%d i=%d", seed, i)

		require.Equal(t, c, back, "往返后应完全一致（seed=%d, i=%d）", seed, i)
		require.Empty(t, risk.ValidateCategory(back), "往返后仍应合法（seed=%d, i=%d）", seed, i)
		again, err := json.Marshal(back)
		require.NoError(t, err)
		require.Equal(t, string(data), string(again), "再次序列化字节一致（seed=%d, i=%d）", seed, i)
	}
}

func TestProperty_随机合法分类全部进入索引(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	var cats []risk.Category
	for i := 0; i < 200; i++ {
		c := randCategory(r)
		c.Code = fmt.Sprintf("c%03d_%s", i, c.Code[:1]) // 保证唯一
		cats = append(cats, c)
	}
	idx, rep := risk.BuildIndex(cats)
	require.True(t, rep.OK(), "%+v", rep)
	assert.Equal(t, len(cats), idx.Len())
	all := idx.All()
	for i := 1; i < len(all); i++ {
		a, b := all[i-1], all[i]
		assert.True(t, a.Priority > b.Priority || (a.Priority == b.Priority && a.Code < b.Code), "排序不满足 优先级降序、code 升序")
	}
}
