package risk_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/risk"
)

func codes(cs []risk.Category) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Code
	}
	return out
}

func withCode(c risk.Category, code string, priority int) risk.Category {
	c.Code, c.Priority = code, priority
	return c
}

func TestBuildIndex_合法分类全部进入且按优先级排序(t *testing.T) {
	in := []risk.Category{
		withCode(validBinary(), "low_one", 1),
		withCode(validCategorical(), "high_one", 9),
		withCode(validOrdinal(), "mid_b", 5),
		withCode(validBinary(), "mid_a", 5),
	}
	idx, rep := risk.BuildIndex(in)
	assert.True(t, rep.OK())
	assert.Empty(t, rep.Excluded)
	// 数值越大越优先；同优先级按 code 升序
	assert.Equal(t, []string{"high_one", "mid_a", "mid_b", "low_one"}, codes(idx.All()))
	assert.Equal(t, 4, idx.Len())
}

func TestBuildIndex_排序与输入顺序无关(t *testing.T) {
	a := []risk.Category{withCode(validBinary(), "aa", 1), withCode(validBinary(), "bb", 1), withCode(validBinary(), "cc", 2)}
	b := []risk.Category{a[2], a[1], a[0]}
	ia, _ := risk.BuildIndex(a)
	ib, _ := risk.BuildIndex(b)
	assert.Equal(t, codes(ia.All()), codes(ib.All()))
	assert.Equal(t, []string{"cc", "aa", "bb"}, codes(ia.All()))
}

func TestBuildIndex_非法分类被排除且Report列出全部问题(t *testing.T) {
	bad := withCode(validBinary(), "bad_one", 3)
	bad.Criteria = ""
	bad.Name = ""
	good := withCode(validOrdinal(), "good_one", 2)
	worse := withCode(validCategorical(), "Worse", 1) // code 不合法

	idx, rep := risk.BuildIndex([]risk.Category{bad, good, worse})

	assert.Equal(t, []string{"good_one"}, codes(idx.All()), "其余分类不受影响")
	_, ok := idx.Get("bad_one")
	assert.False(t, ok)

	require.Len(t, rep.Excluded, 2)
	assert.False(t, rep.OK())
	assert.Equal(t, 0, rep.Excluded[0].Position)
	assert.Equal(t, "bad_one", rep.Excluded[0].Key)
	got := map[risk.Code]bool{}
	for _, is := range rep.Excluded[0].Issues {
		got[is.Code] = true
	}
	assert.True(t, got[risk.CodeCategoryCriteriaEmpty])
	assert.True(t, got[risk.CodeCategoryNameEmpty])
	assert.Len(t, rep.Excluded[0].Issues, 2, "列出全部问题")

	assert.Equal(t, 2, rep.Excluded[1].Position)
	assert.Equal(t, "Worse", rep.Excluded[1].Key)
	assert.Equal(t, risk.CodeCategoryCodeInvalid, rep.Excluded[1].Issues[0].Code)
}

func TestBuildIndex_重复code的分类全部被排除(t *testing.T) {
	a := withCode(validBinary(), "same_code", 1)
	b := withCode(validOrdinal(), "same_code", 2)
	c := withCode(validBinary(), "other_code", 3)
	idx, rep := risk.BuildIndex([]risk.Category{a, b, c})

	assert.Equal(t, []string{"other_code"}, codes(idx.All()))
	require.Len(t, rep.Excluded, 2)
	for i, ex := range rep.Excluded {
		assert.Equal(t, i, ex.Position)
		assert.Equal(t, "same_code", ex.Key)
		require.Len(t, ex.Issues, 1)
		assert.Equal(t, risk.CodeCategoryCodeDuplicate, ex.Issues[0].Code)
		assert.Equal(t, "code", ex.Issues[0].Path)
		assert.NotEmpty(t, ex.Issues[0].Message)
	}
}

func TestBuildIndex_重复的非法code只报告code不合法(t *testing.T) {
	a := withCode(validBinary(), "Bad", 1)
	b := withCode(validBinary(), "Bad", 1)
	_, rep := risk.BuildIndex([]risk.Category{a, b})
	require.Len(t, rep.Excluded, 2)
	for _, ex := range rep.Excluded {
		require.Len(t, ex.Issues, 1)
		assert.Equal(t, risk.CodeCategoryCodeInvalid, ex.Issues[0].Code)
	}
}

func TestBuildIndex_空输入(t *testing.T) {
	idx, rep := risk.BuildIndex(nil)
	assert.Equal(t, 0, idx.Len())
	assert.Empty(t, idx.All())
	assert.Empty(t, idx.Enabled())
	assert.True(t, rep.OK())
}

func TestIndex_Enabled与Get(t *testing.T) {
	on := withCode(validBinary(), "on_one", 1)
	off := withCode(validBinary(), "off_one", 5)
	off.Enabled = false
	labelOnly := withCode(validBinary(), "label_only", 8)
	labelOnly.Inject = false
	labelOnly.Backfill = nil
	idx, rep := risk.BuildIndex([]risk.Category{on, off, labelOnly})
	require.True(t, rep.OK())
	assert.Equal(t, []string{"label_only", "on_one"}, codes(idx.Enabled()))
	assert.Equal(t, []string{"on_one"}, codes(idx.Injectable()))
}

func TestIndex_Enabled与Get_原有断言(t *testing.T) {
	on := withCode(validBinary(), "on_one", 1)
	off := withCode(validBinary(), "off_one", 5)
	off.Enabled = false
	idx, rep := risk.BuildIndex([]risk.Category{on, off})
	require.True(t, rep.OK())

	assert.Equal(t, []string{"off_one", "on_one"}, codes(idx.All()), "禁用的分类仍在索引中")
	assert.Equal(t, []string{"on_one"}, codes(idx.Enabled()))

	c, ok := idx.Get("off_one")
	require.True(t, ok)
	assert.False(t, c.Enabled)
	_, ok = idx.Get("missing")
	assert.False(t, ok)
}

func TestBuildIndex_索引与入参互不影响(t *testing.T) {
	in := []risk.Category{validCategorical(), withCode(validOrdinal(), "ordi", 0)}
	idx, rep := risk.BuildIndex(in)
	require.True(t, rep.OK())

	// 之后修改入参，索引不变
	in[0].Question.Options[0].Value = "mutated"
	in[0].Backfill.Target.ID = "mutated"
	in[1].Overrides["decisions"].Levels[0].Label = "mutated"

	c, _ := idx.Get("topic_class")
	assert.Equal(t, "safe", c.Question.Options[0].Value)
	assert.Equal(t, "caller_q2", c.Backfill.Target.ID)
	o, _ := idx.Get("ordi")
	assert.Equal(t, "none", o.Overrides["decisions"].Levels[0].Label)
}
