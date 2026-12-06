package rules

import (
	"regexp/syntax"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACAutomaton_OverlappingAndDuplicatePatterns(t *testing.T) {
	patterns := []string{"abc", "bc", "c", "aab", "ab", "诈骗", "骗", "dup", "dup"}
	ac, err := newACAutomaton(patterns)
	require.NoError(t, err)
	type hit struct {
		patID int
		start int
		end   int
	}
	var hits []hit
	text := "xaaabcyab诈骗zdup"
	ac.scan(text, func(patID, start, end int) {
		hits = append(hits, hit{patID: patID, start: start, end: end})
	})

	// 验证所有重叠子串与重复模式 ID 都在期望原字节位置出现。
	got := make(map[string][]string)
	dupCount := 0
	for _, h := range hits {
		pat := patterns[h.patID]
		got[pat] = append(got[pat], text[h.start:h.end])
		if pat == "dup" {
			dupCount++
		}
	}
	assert.Equal(t, []string{"ab", "ab"}, got["ab"])
	assert.Equal(t, []string{"aab"}, got["aab"])
	assert.Equal(t, []string{"abc"}, got["abc"])
	assert.Equal(t, []string{"bc"}, got["bc"])
	assert.Equal(t, []string{"c"}, got["c"])
	assert.Equal(t, []string{"诈骗"}, got["诈骗"])
	assert.Equal(t, []string{"骗"}, got["骗"])
	assert.Equal(t, 2, dupCount)
}

func TestACAutomaton_ByteClasses255And256(t *testing.T) {
	for _, count := range []int{255, 256} {
		patterns := make([]string, count)
		for i := 0; i < count; i++ {
			patterns[i] = string([]byte{byte(i), 'X'})
		}
		ac, err := newACAutomaton(patterns)
		require.NoError(t, err)
		assert.Equal(t, uint32(256), ac.stride)

		// 验证第 0 字节和最后一个出现字节都能准确命中，未用字节（255）在 255 类下安全回到根。
		hay := string([]byte{byte(0), 'X', byte(count - 1), 'X', 255})
		var matched []int
		ac.scan(hay, func(patID, start, end int) {
			matched = append(matched, patID)
			assert.Equal(t, patterns[patID], hay[start:end])
		})
		assert.Equal(t, []int{0, count - 1}, matched)
	}
}

func TestFold_ZeroAllocFastPathAndUnicodeOffsets(t *testing.T) {
	// 1. 纯小写 ASCII + 中文（无需折叠时直接复用原字符串且 omap 为 nil）。
	plain := "今天系统巡检 normal status ok 123"
	folded, omap, valid := fold(plain)
	assert.Equal(t, plain, folded)
	assert.Nil(t, omap)
	assert.True(t, valid)

	// 2. 含大写 ASCII + 中文（不改变字节长度，omap 仍为 nil）。
	mixed := "Hello 世界 WORLD"
	folded, omap, valid = fold(mixed)
	assert.Equal(t, "hello 世界 world", folded)
	assert.Nil(t, omap)
	assert.True(t, valid)

	// 3. 含长度变化的 Unicode SimpleFold（U+212A -> k, U+017F -> s），omap 准确映射回原位置。
	uni := "前\u212A中\u017F后"
	folded, omap, valid = fold(uni)
	assert.Equal(t, "前k中s后", folded)
	require.NotNil(t, omap)
	assert.True(t, valid)
	kIdx := strings.Index(folded, "k")
	sIdx := strings.Index(folded, "s")
	assert.Equal(t, strings.Index(uni, "\u212A"), toOrig(omap, kIdx))
	assert.Equal(t, strings.Index(uni, "\u017F"), toOrig(omap, sIdx))

	// 4. Unicode 字节膨胀折叠（U+023A 2 字节 -> U+2C65 3 字节）也保持精准原字节偏移映射。
	exp := "前\u023A后tail"
	folded, omap, valid = fold(exp)
	assert.Equal(t, "前\u2C65后tail", folded)
	require.NotNil(t, omap)
	assert.True(t, valid)
	tIdx := strings.Index(folded, "tail")
	assert.Equal(t, strings.Index(exp, "tail"), toOrig(omap, tIdx))

	// 5. 非法 UTF-8 标记 valid=false 但仍能折叠其他字节且不崩溃。
	bad := "A\xffB"
	folded, _, valid = fold(bad)
	assert.Equal(t, "a\xffb", folded)
	assert.False(t, valid)
}

func TestRegexRequiredLiterals_SoundnessAndSelection(t *testing.T) {
	cases := []struct {
		name     string
		pattern  string
		wantAny  bool     // 预期应抽出至少 1 个必含字面量（false 表示安全回退为 nil）
		sampleIn []string // 这些必定匹配该正则的输入，经 fold 后必须包含抽出的某个字面量
	}{
		{
			name:     "大小写不敏感分支",
			pattern:  `(?i)(?:refund|chargeback)[_-]?\d{4,6}`,
			wantAny:  true,
			sampleIn: []string{"REFUND-1234", "ChargeBack_99999"},
		},
		{
			name:     "中文固定前缀加字符类",
			pattern:  `加微[信vV][:：]?\s*[a-zA-Z0-9_-]{6,20}`,
			wantAny:  true,
			sampleIn: []string{"请加微信: abc_123", "加微V：test-01"},
		},
		{
			name:     "Unicode Kelvin 与长 s 在 (?i) 下的字面量折叠一致性",
			pattern:  `(?i)kelvin_stop`,
			wantAny:  true,
			sampleIn: []string{"\u212Aelvin_\u017Ftop", "KELVIN_STOP"},
		},
		{
			name:     "纯字符类无固定字面量应安全放弃预过滤",
			pattern:  `\b\d{16}\b`,
			wantAny:  false,
			sampleIn: []string{"6222021234567890"},
		},
		{
			name:     "可选整体分支无固定字面量应安全放弃预过滤",
			pattern:  `(?:abc)?\d{4}`,
			wantAny:  false,
			sampleIn: []string{"9999"},
		},
		{
			name:     "超过16分支的Alternation应放弃预过滤避免膨胀",
			pattern:  `(?:aa01|bb02|cc03|dd04|ee05|ff06|gg07|hh08|ii09|jj10|kk11|ll12|mm13|nn14|oo15|pp16|qq17)\d+`,
			wantAny:  false,
			sampleIn: []string{"aa01123"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syn, err := syntax.Parse(tc.pattern, syntax.Perl)
			require.NoError(t, err)
			lits := regexRequiredLiterals(syn)
			if !tc.wantAny {
				assert.Empty(t, lits)
				return
			}
			require.NotEmpty(t, lits)
			for _, in := range tc.sampleIn {
				fIn, _, valid := fold(in)
				require.True(t, valid)
				matched := false
				for _, lit := range lits {
					if strings.Contains(fIn, lit) {
						matched = true
						break
					}
				}
				assert.True(t, matched, "输入 %q 折叠后 %q 必须包含必含字面量之一 %v", in, fIn, lits)
			}
		})
	}
}
