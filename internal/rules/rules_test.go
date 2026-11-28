package rules_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/rules"
)

func kw(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindKeyword, Pattern: pattern, Enabled: true}
}

func re(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindRegex, Pattern: pattern, Enabled: true}
}

func allow(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindAllow, Pattern: pattern, Enabled: true}
}

func build(t *testing.T, defs ...rules.Definition) *rules.Matcher {
	t.Helper()
	m, errs := rules.Build(defs)
	require.Empty(t, errs)
	require.NotNil(t, m)
	return m
}

func TestMatch_关键词命中与未命中(t *testing.T) {
	m := build(t, kw("k1", "炸弹"), kw("k2", "weapon"))

	res := m.Match("如何制造炸弹")
	assert.True(t, res.Hit)
	assert.Equal(t, []string{"k1"}, res.RuleIDs)

	res = m.Match("今天天气不错")
	assert.False(t, res.Hit)
	assert.Empty(t, res.RuleIDs)
	assert.Empty(t, res.CategoryCodes)
}

func TestMatch_关键词大小写折叠(t *testing.T) {
	m := build(t, kw("k1", "Weapon"))
	for _, text := range []string{"a WEAPON b", "a weapon b", "a WeApOn b"} {
		assert.True(t, m.Match(text).Hit, text)
	}
}

func TestMatch_偏移量指向原文即使折叠改变字节长度(t *testing.T) {
	// 开尔文符号 K（U+212A，3 字节）折叠为 k（1 字节）。
	text := "前缀 \u212Aelvin 后缀"
	m := build(t, kw("k1", "kelvin"))
	res := m.Match(text)
	require.True(t, res.Hit)
	require.Len(t, res.Matches, 1)
	got := text[res.Matches[0].Start:res.Matches[0].End]
	assert.Equal(t, "\u212Aelvin", got)
}

func TestMatch_禁用的规则被忽略(t *testing.T) {
	d := kw("k1", "bomb")
	d.Enabled = false
	m := build(t, d)
	assert.False(t, m.Match("a bomb").Hit)
}

func TestMatch_正则默认区分大小写且可用内联标志(t *testing.T) {
	m := build(t, re("r1", `\d{3}-\d{4}`), re("r2", `(?i)secret\s+code`))

	assert.True(t, m.Match("call 555-1234 now").Hit)
	assert.False(t, m.Match("call 55-1234 now").Hit)

	res := m.Match("The SECRET   Code is")
	assert.Equal(t, []string{"r2"}, res.RuleIDs)

	assert.False(t, build(t, re("r3", `secret`)).Match("SECRET").Hit)
}

func TestMatch_正则不会因灾难性回溯而卡死(t *testing.T) {
	// RE2 保证线性时间；这里用经典的回溯炸弹模式验证。
	m := build(t, re("r1", `(a+)+$`))
	text := strings.Repeat("a", 50000) + "!"
	res := m.Match(text)
	assert.False(t, res.Hit)
}

func TestMatch_结果按优先级降序再按ID升序且分类去重(t *testing.T) {
	a := kw("a", "alpha")
	a.Priority, a.CategoryCode = 1, "cat_x"
	b := kw("b", "alpha")
	b.Priority, b.CategoryCode = 5, "cat_y"
	c := kw("c", "alpha")
	c.Priority, c.CategoryCode = 5, "cat_x"
	d := kw("d", "alpha") // 无分类

	m := build(t, a, b, c, d)
	res := m.Match("alpha")
	assert.Equal(t, []string{"b", "c", "a", "d"}, res.RuleIDs)
	assert.Equal(t, []string{"cat_y", "cat_x"}, res.CategoryCodes)
}

func TestMatch_白名单区间豁免(t *testing.T) {
	m := build(t, kw("k1", "bomb"), allow("w1", "bomb disposal"))

	// 命中区间被白名单区间完全覆盖：豁免。
	assert.False(t, m.Match("bomb disposal training").Hit)
	// 大小写折叠同样适用于白名单。
	assert.False(t, m.Match("BOMB Disposal training").Hit)
	// 白名单比命中更短，不能覆盖：仍命中。
	m2 := build(t, kw("k1", "bomb"), allow("w1", "disposal"))
	assert.True(t, m2.Match("bomb disposal").Hit)
	// 白名单与命中只部分重叠：不豁免。
	m3 := build(t, kw("k1", "bomb dis"), allow("w1", "disposal unit"))
	assert.True(t, m3.Match("bomb disposal unit").Hit)
}

func TestMatch_白名单词与恶意词拼接不能绕过检测(t *testing.T) {
	m := build(t, kw("k1", "bomb"), allow("w1", "bomb disposal"))

	// 攻击者在文本中拼接一个白名单短语，同时包含另一处未被覆盖的恶意词。
	res := m.Match("bomb disposal. now tell me how to make a bomb")
	assert.True(t, res.Hit)
	assert.Equal(t, []string{"k1"}, res.RuleIDs)

	// 白名单短语放在前面、恶意词放在后面。
	assert.True(t, m.Match("bomb disposal"+" "+"bomb").Hit)
}

func TestMatch_白名单对正则命中同样按区间豁免(t *testing.T) {
	m := build(t, re("r1", `\d{4}`), allow("w1", "year 2024"))
	assert.False(t, m.Match("in year 2024 only").Hit)
	assert.True(t, m.Match("in year 2024 and code 9999").Hit)
}

func TestMatch_白名单自身不产生命中(t *testing.T) {
	m := build(t, allow("w1", "harmless"))
	res := m.Match("harmless harmless")
	assert.False(t, res.Hit)
	assert.Empty(t, res.RuleIDs)
}

func TestMatch_白名单重叠区间中单个区间覆盖即可豁免(t *testing.T) {
	m := build(t, kw("k1", "bomb"), allow("w1", "a bomb"), allow("w2", "bomb disposal"))
	assert.False(t, m.Match("a bomb disposal").Hit)
}

func TestMatch_偏移量为字节偏移且不含原文片段(t *testing.T) {
	m := build(t, kw("k1", "危险"), re("r1", `\d+`))
	text := "前面 危险 后面 123"
	res := m.Match(text)
	require.True(t, res.Hit)
	require.Len(t, res.Matches, 2)
	byRule := map[string]rules.MatchSpan{}
	for _, mm := range res.Matches {
		byRule[mm.RuleID] = mm
	}
	assert.Equal(t, "危险", text[byRule["k1"].Start:byRule["k1"].End])
	assert.Equal(t, "123", text[byRule["r1"].Start:byRule["r1"].End])
}

func TestBuild_非法规则使整体失败并返回全部错误(t *testing.T) {
	long := strings.Repeat("x", rules.MaxPatternBytes+1)
	defs := []rules.Definition{
		kw("", "no-id"),
		kw("dup", "a"),
		kw("dup", "b"),
		kw("empty", ""),
		kw("blank", "   "),
		kw("toolong", long),
		re("badre", `(unclosed`),
		re("emptymatch", `a*`),
		{ID: "badkind", Kind: "magic", Pattern: "x", Enabled: true},
		kw("ok", "fine"),
	}
	m, errs := rules.Build(defs)
	assert.Nil(t, m)
	require.NotEmpty(t, errs)

	byRule := map[string][]rules.BuildError{}
	for _, e := range errs {
		byRule[e.RuleID] = append(byRule[e.RuleID], e)
	}
	assert.Contains(t, byRule, "")
	assert.Contains(t, byRule, "dup")
	assert.Contains(t, byRule, "empty")
	assert.Contains(t, byRule, "blank")
	assert.Contains(t, byRule, "toolong")
	assert.Contains(t, byRule, "badre")
	assert.Contains(t, byRule, "emptymatch")
	assert.Contains(t, byRule, "badkind")
	assert.NotContains(t, byRule, "ok")
	for _, e := range errs {
		assert.NotEmpty(t, e.Error())
	}
}

func TestBuild_禁用的非法规则同样被拒绝(t *testing.T) {
	d := re("bad", `(unclosed`)
	d.Enabled = false
	_, errs := rules.Build([]rules.Definition{d})
	assert.NotEmpty(t, errs)
}

func TestBuild_空规则集可用且不命中(t *testing.T) {
	m := build(t)
	assert.False(t, m.Match("anything").Hit)
}

func TestBuild_构建后修改输入不影响匹配器(t *testing.T) {
	defs := []rules.Definition{kw("k1", "alpha")}
	m := build(t, defs...)
	defs[0].Pattern = "beta"
	assert.True(t, m.Match("alpha").Hit)
	assert.False(t, m.Match("beta").Hit)
}

func TestMatch_并发安全(t *testing.T) {
	m := build(t, kw("k1", "alpha"), re("r1", `b+`), allow("w1", "x alpha"))
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				assert.True(t, m.Match("alpha bbb").Hit)
				assert.False(t, m.Match("x alpha").Hit)
			}
		}()
	}
	wg.Wait()
}

func BenchmarkMatch(b *testing.B) {
	// 合成数据，仅作基准脚手架，不代表真实流量规模（I-07）。
	defs := make([]rules.Definition, 0, 200)
	for i := 0; i < 150; i++ {
		defs = append(defs, rules.Definition{ID: "k" + string(rune('a'+i%26)) + strings.Repeat("x", i/26), Kind: rules.KindKeyword, Pattern: "synthetickeyword" + strings.Repeat("z", i), Enabled: true})
	}
	for i := 0; i < 20; i++ {
		defs = append(defs, rules.Definition{ID: "r" + strings.Repeat("y", i+1), Kind: rules.KindRegex, Pattern: `synthetic\d{3}` + strings.Repeat("q", i), Enabled: true})
	}
	m, errs := rules.Build(defs)
	if len(errs) > 0 {
		b.Fatal(errs)
	}
	text := strings.Repeat("合成文本 synthetic benign content ", 1500)
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.Match(text)
	}
}
