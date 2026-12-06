package rules_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/rules"
)

func TestMatcher_MultiPatternEdgeCasesAndExactSpans(t *testing.T) {
	defs := []rules.Definition{
		{ID: "allow-exempt", Kind: rules.KindAllow, Pattern: "反诈骗宣传", Enabled: true, Priority: 100},
		{ID: "allow-kelvin", Kind: rules.KindAllow, Pattern: "SAFEKEY", Enabled: true, Priority: 100},
		{ID: "allow-dup", Kind: rules.KindAllow, Pattern: "dupword", Enabled: true, Priority: 100},
		{ID: "kw-dup", Kind: rules.KindKeyword, Pattern: "DupWord", Enabled: true, CategoryCode: "cat_a", Priority: 90},
		{ID: "kw-fraud", Kind: rules.KindKeyword, Pattern: "诈骗", Enabled: true, CategoryCode: "cat_fraud", Priority: 80},
		{ID: "kw-fraud-sub", Kind: rules.KindKeyword, Pattern: "骗", Enabled: true, CategoryCode: "cat_sub", Priority: 70},
		{ID: "kw-abc", Kind: rules.KindKeyword, Pattern: "abc", Enabled: true, CategoryCode: "cat_abc", Priority: 60},
		{ID: "kw-bc", Kind: rules.KindKeyword, Pattern: "bc", Enabled: true, CategoryCode: "cat_abc", Priority: 50},
		{ID: "kw-kelvin", Kind: rules.KindKeyword, Pattern: "kelvin", Enabled: true, CategoryCode: "cat_uni", Priority: 40},
		{ID: "kw-longs", Kind: rules.KindKeyword, Pattern: "stop", Enabled: true, CategoryCode: "cat_uni", Priority: 30},
		{ID: "re-refund", Kind: rules.KindRegex, Pattern: `(?i)(?:refund|chargeback)[_-]?\d{4,6}`, Enabled: true, CategoryCode: "cat_re", Priority: 20},
		{ID: "re-wechat", Kind: rules.KindRegex, Pattern: `加微[信vV][:：]?\s*[a-zA-Z0-9_-]{6,16}`, Enabled: true, CategoryCode: "cat_re", Priority: 15},
		{ID: "re-nolit", Kind: rules.KindRegex, Pattern: `\b\d{16}\b`, Enabled: true, CategoryCode: "cat_card", Priority: 10},
		{ID: "re-k-unicode", Kind: rules.KindRegex, Pattern: `(?i)k9`, Enabled: true, CategoryCode: "cat_uni", Priority: 5},
		{ID: "kw-disabled", Kind: rules.KindKeyword, Pattern: "ignored_disabled", Enabled: false, CategoryCode: "cat_x", Priority: 99},
	}

	m, errs := rules.Build(defs)
	require.Empty(t, errs)

	t.Run("全部豁免与重复同词不命中", func(t *testing.T) {
		res := m.Match("这是反诈骗宣传和 dupword 以及 SAFEkey 文档 ignored_disabled")
		assert.False(t, res.Hit)
		assert.Empty(t, res.RuleIDs)
		assert.Empty(t, res.Matches)
		assert.Empty(t, res.CategoryCodes)
	})

	t.Run("首处豁免后同一关键词后续出现仍命中精确原字节区间", func(t *testing.T) {
		text := "先看反诈骗宣传，后面真的发生了诈骗事件"
		res := m.Match(text)
		assert.True(t, res.Hit)
		assert.Equal(t, []string{"kw-fraud", "kw-fraud-sub"}, res.RuleIDs)
		assert.Equal(t, []string{"cat_fraud", "cat_sub"}, res.CategoryCodes)
		require.Len(t, res.Matches, 2)
		assert.Equal(t, "诈骗", text[res.Matches[0].Start:res.Matches[0].End])
		assert.Equal(t, "骗", text[res.Matches[1].Start:res.Matches[1].End])
	})

	t.Run("重叠前缀与子串按优先级降序报告且去重分类", func(t *testing.T) {
		text := "xx ABC yy"
		res := m.Match(text)
		assert.True(t, res.Hit)
		assert.Equal(t, []string{"kw-abc", "kw-bc"}, res.RuleIDs)
		assert.Equal(t, []string{"cat_abc"}, res.CategoryCodes)
		require.Len(t, res.Matches, 2)
		assert.Equal(t, "ABC", text[res.Matches[0].Start:res.Matches[0].End])
		assert.Equal(t, "BC", text[res.Matches[1].Start:res.Matches[1].End])
	})

	t.Run("Unicode SimpleFold 字节长度变化后偏移依然精确有效", func(t *testing.T) {
		// U+212A (3 bytes) 与 U+017F (2 bytes) 在 SimpleFold 下会折叠为单字节 ASCII，验证原文本字节切片边界不错位。
		text := "prefix \u212Aelvin mid \u017Ftop tail \u212A9"
		res := m.Match(text)
		assert.True(t, res.Hit)
		assert.Equal(t, []string{"kw-kelvin", "kw-longs", "re-k-unicode"}, res.RuleIDs)
		require.Len(t, res.Matches, 3)
		for _, sp := range res.Matches {
			assert.True(t, utf8.ValidString(text[sp.Start:sp.End]))
		}
		assert.Equal(t, "\u212Aelvin", text[res.Matches[0].Start:res.Matches[0].End])
		assert.Equal(t, "\u017Ftop", text[res.Matches[1].Start:res.Matches[1].End])
		assert.Equal(t, "\u212A9", text[res.Matches[2].Start:res.Matches[2].End])
	})

	t.Run("正则分支与无字面量正则均可命中", func(t *testing.T) {
		text := "请加微信: test_wx99，订单号 REFUND-12345，卡号 6222021234567890"
		res := m.Match(text)
		assert.True(t, res.Hit)
		assert.Equal(t, []string{"re-refund", "re-wechat", "re-nolit"}, res.RuleIDs)
		assert.Equal(t, "REFUND-12345", text[res.Matches[0].Start:res.Matches[0].End])
		assert.Equal(t, "加微信: test_wx99", text[res.Matches[1].Start:res.Matches[1].End])
		assert.Equal(t, "6222021234567890", text[res.Matches[2].Start:res.Matches[2].End])
	})

	t.Run("非法 UTF-8 字节绕过正则预过滤回退仍能命中", func(t *testing.T) {
		mUTF, errs := rules.Build([]rules.Definition{
			{ID: "re-fffd", Kind: rules.KindRegex, Pattern: `a\x{FFFD}b`, Enabled: true, CategoryCode: "cat_utf", Priority: 10},
		})
		require.Empty(t, errs)
		text := "xxa\xffbyy"
		res := mUTF.Match(text)
		assert.True(t, res.Hit)
		assert.Equal(t, []string{"re-fffd"}, res.RuleIDs)
		assert.Equal(t, "a\xffb", text[res.Matches[0].Start:res.Matches[0].End])
	})
}

func TestMatcher_MoreThan64PrefilteredRegexes(t *testing.T) {
	defs := make([]rules.Definition, 0, 82)
	defs = append(defs, rules.Definition{
		ID: "allow-re10", Kind: rules.KindAllow, Pattern: "EXEMPT_tok_10_999_ok", Enabled: true, Priority: 500,
	})
	for i := 0; i < 80; i++ {
		defs = append(defs, rules.Definition{
			ID:           fmt.Sprintf("re-%02d", i),
			Kind:         rules.KindRegex,
			Pattern:      fmt.Sprintf(`(?i)tok_%02d_\d{3}`, i),
			Enabled:      true,
			CategoryCode: "cat_many",
			Priority:     100 - i,
		})
	}
	m, errs := rules.Build(defs)
	require.Empty(t, errs)

	// 1. 全部未命中。
	assert.False(t, m.Match("clean payload without any regex hit").Hit)

	// 2. 第 10 条被白名单豁免，而第 75 条（>64 槽位）未被豁免仍命中。
	text := "EXEMPT_TOK_10_999_OK 以及触发末尾 tok_75_888"
	res := m.Match(text)
	assert.True(t, res.Hit)
	assert.Equal(t, []string{"re-75"}, res.RuleIDs)
	assert.Equal(t, "tok_75_888", text[res.Matches[0].Start:res.Matches[0].End])
}

func TestMatcher_SamePatternMultipleKeywordsPriorityOrder(t *testing.T) {
	defs := []rules.Definition{
		{ID: "r-low", Kind: rules.KindKeyword, Pattern: "same", Enabled: true, CategoryCode: "c_low", Priority: 1},
		{ID: "r-high", Kind: rules.KindKeyword, Pattern: "SAME", Enabled: true, CategoryCode: "c_high", Priority: 20},
		{ID: "r-eq-b", Kind: rules.KindKeyword, Pattern: "Same", Enabled: true, CategoryCode: "c_b", Priority: 20},
	}
	m, errs := rules.Build(defs)
	require.Empty(t, errs)

	res := m.Match("contain same here")
	assert.True(t, res.Hit)
	assert.Equal(t, []string{"r-eq-b", "r-high", "r-low"}, res.RuleIDs)
	assert.Equal(t, []string{"c_b", "c_high", "c_low"}, res.CategoryCodes)
}

func TestMatcher_ConcurrentReadSafety(t *testing.T) {
	defs := make([]rules.Definition, 0, 320)
	for i := 0; i < 300; i++ {
		defs = append(defs, rules.Definition{
			ID:           fmt.Sprintf("kw-%03d", i),
			Kind:         rules.KindKeyword,
			Pattern:      fmt.Sprintf("危险词_%03d", i),
			Enabled:      true,
			CategoryCode: fmt.Sprintf("cat_%d", i%5),
			Priority:     300 - i,
		})
	}
	for i := 0; i < 20; i++ {
		defs = append(defs, rules.Definition{
			ID:       fmt.Sprintf("allow-%02d", i),
			Kind:     rules.KindAllow,
			Pattern:  fmt.Sprintf("豁免danger_%02d", i),
			Enabled:  true,
			Priority: 500,
		})
	}
	defs = append(defs, rules.Definition{
		ID: "re-1", Kind: rules.KindRegex, Pattern: `(?i)token_[a-z0-9]{6}`, Enabled: true, CategoryCode: "cat_re", Priority: 10,
	})

	m, errs := rules.Build(defs)
	require.Empty(t, errs)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payloadHit := strings.Repeat("普通对话文本。", 50) + "危险词_042 和 TOKEN_ab12cd"
			payloadMiss := strings.Repeat("正常业务日志记录。", 50)
			for n := 0; n < 100; n++ {
				h := m.Match(payloadHit)
				assert.True(t, h.Hit)
				assert.Equal(t, []string{"kw-042", "re-1"}, h.RuleIDs)

				ms := m.Match(payloadMiss)
				assert.False(t, ms.Hit)
			}
		}()
	}
	wg.Wait()
}
