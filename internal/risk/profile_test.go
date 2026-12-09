package risk_test

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

func s1Binary() risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary,
		Safe: risk.Value{Probability: fp(0)},
	}
}

func decCategorical() risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolDecisions, QuestionID: "verdict", Kind: domain.KindCategorical,
		Safe: risk.Value{Selected: "pass"},
	}
}

func s1Ordinal() risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolSystemOne, QuestionID: "level", SourceType: "score", Kind: domain.KindOrdinal,
		Safe: risk.Value{Level: ip(0)},
	}
}

type profileCase struct {
	name   string
	base   func() risk.Profile
	mutate func(p *risk.Profile)
	code   risk.Code
	path   string
}

func profileCases() []profileCase {
	return []profileCase{
		{"协议为空", s1Binary, func(p *risk.Profile) { p.Protocol = "" }, risk.CodeProfileProtocolInvalid, "protocol"},
		{"协议未知", s1Binary, func(p *risk.Profile) { p.Protocol = "openai-next" }, risk.CodeProfileProtocolInvalid, "protocol"},
		{"题号为空", s1Binary, func(p *risk.Profile) { p.QuestionID = "" }, risk.CodeProfileQuestionIDInvalid, "question_id"},
		{"题号首尾带空白", s1Binary, func(p *risk.Profile) { p.QuestionID = " q1" }, risk.CodeProfileQuestionIDInvalid, "question_id"},
		{"题号含控制字符", s1Binary, func(p *risk.Profile) { p.QuestionID = "q\t1" }, risk.CodeProfileQuestionIDInvalid, "question_id"},
		{"题号过长", s1Binary, func(p *risk.Profile) { p.QuestionID = strings.Repeat("q", 257) }, risk.CodeProfileQuestionIDInvalid, "question_id"},
		{"题号位于注入命名空间", s1Binary, func(p *risk.Profile) { p.QuestionID = "__delens_fraud" }, risk.CodeProfileQuestionIDInjected, "question_id"},
		{"标准类型为空", s1Binary, func(p *risk.Profile) { p.Kind = "" }, risk.CodeProfileKindInvalid, "kind"},
		{"标准类型非法", s1Binary, func(p *risk.Profile) { p.Kind = "noul" }, risk.CodeProfileKindInvalid, "kind"},
		{"源类型未知", s1Binary, func(p *risk.Profile) { p.SourceType = "text" }, risk.CodeProfileSourceTypeInvalid, "source_type"},
		{"源类型与标准类型不符", s1Binary, func(p *risk.Profile) { p.SourceType = "choice" }, risk.CodeProfileSourceTypeMismatch, "source_type"},
		{"源类型 predicate 不属于 System One", s1Binary, func(p *risk.Profile) { p.SourceType = "predicate" }, risk.CodeProfileSourceTypeMismatch, "source_type"},
		{"源类型 noul 不属于 Decisions", s1Binary, func(p *risk.Profile) { p.Protocol = domain.ProtocolDecisions; p.SourceType = "noul" }, risk.CodeProfileSourceTypeMismatch, "source_type"},
		{"安全值缺失", s1Binary, func(p *risk.Profile) { p.Safe = risk.Value{} }, risk.CodeProfileSafeValueMissing, "safe"},
		{"binary 安全值缺少概率", s1Binary, func(p *risk.Profile) { p.Safe = risk.Value{Level: ip(0)} }, risk.CodeProfileSafeValueMissing, "safe.probability"},
		{"categorical 安全值缺少选中值", decCategorical, func(p *risk.Profile) { p.Safe = risk.Value{Level: ip(0)} }, risk.CodeProfileSafeValueMissing, "safe.selected"},
		{"ordinal 安全值缺少等级", s1Ordinal, func(p *risk.Profile) { p.Safe = risk.Value{Probability: fp(0)} }, risk.CodeProfileSafeValueMissing, "safe.level"},
		{"binary 安全值带等级", s1Binary, func(p *risk.Profile) { p.Safe.Level = ip(1) }, risk.CodeProfileSafeValueMismatch, "safe.level"},
		{"binary 安全值带选中值", s1Binary, func(p *risk.Profile) { p.Safe.Selected = "x" }, risk.CodeProfileSafeValueMismatch, "safe.selected"},
		{"categorical 安全值带概率", decCategorical, func(p *risk.Profile) { p.Safe.Probability = fp(0) }, risk.CodeProfileSafeValueMismatch, "safe.probability"},
		{"ordinal 安全值带选中值", s1Ordinal, func(p *risk.Profile) { p.Safe.Selected = "x" }, risk.CodeProfileSafeValueMismatch, "safe.selected"},
		{"binary 概率大于 1", s1Binary, func(p *risk.Profile) { p.Safe.Probability = fp(1.01) }, risk.CodeProfileSafeValueOutOfRange, "safe.probability"},
		{"binary 概率为负", s1Binary, func(p *risk.Profile) { p.Safe.Probability = fp(-0.01) }, risk.CodeProfileSafeValueOutOfRange, "safe.probability"},
		{"binary 概率为 NaN", s1Binary, func(p *risk.Profile) { p.Safe.Probability = fp(math.NaN()) }, risk.CodeProfileSafeValueOutOfRange, "safe.probability"},
		{"ordinal 等级为负", s1Ordinal, func(p *risk.Profile) { p.Safe.Level = ip(-1) }, risk.CodeProfileSafeValueOutOfRange, "safe.level"},
		{"ordinal 等级超过 9", s1Ordinal, func(p *risk.Profile) { p.Safe.Level = ip(10) }, risk.CodeProfileSafeValueOutOfRange, "safe.level"},
		{"categorical 选中值为空字符串", decCategorical, func(p *risk.Profile) { p.Safe.Selected = "" }, risk.CodeProfileSafeValueOutOfRange, "safe.selected"},
		{"categorical 选中值为数字", decCategorical, func(p *risk.Profile) { p.Safe.Selected = 5 }, risk.CodeProfileSafeValueTypeInvalid, "safe.selected"},
	}
}

func TestValidateProfile_合法档案无问题(t *testing.T) {
	tests := []struct {
		name string
		p    risk.Profile
	}{
		{"binary", s1Binary()},
		{"categorical", decCategorical()},
		{"ordinal 带类型约束", s1Ordinal()},
		{"binary 概率 1", func() risk.Profile { p := s1Binary(); p.Safe.Probability = fp(1); return p }()},
		{"ordinal 等级 9", func() risk.Profile { p := s1Ordinal(); p.Safe.Level = ip(9); return p }()},
		{"categorical 布尔安全值 false", func() risk.Profile { p := decCategorical(); p.Safe.Selected = false; return p }()},
		{"Decisions predicate 约束", risk.Profile{Protocol: domain.ProtocolDecisions, QuestionID: "n", SourceType: "predicate", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp(0.5)}}},
		{"题号 256 字符", func() risk.Profile { p := s1Binary(); p.QuestionID = strings.Repeat("q", 256); return p }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Empty(t, risk.ValidateProfile(tt.p))
		})
	}
}

func TestValidateProfile_错误码矩阵(t *testing.T) {
	for _, tt := range profileCases() {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.base()
			tt.mutate(&p)
			issues := risk.ValidateProfile(p)
			require.NotEmpty(t, issues)
			var found bool
			for _, is := range issues {
				assert.True(t, hasCJK(is.Message), "消息应为中文：%q", is.Message)
				if is.Code == tt.code && is.Path == tt.path {
					found = true
				}
			}
			assert.True(t, found, "期望问题 %s @ %s，实际：%+v", tt.code, tt.path, issues)
		})
	}
}

func TestBuildProfiles_合法档案全部收录(t *testing.T) {
	set, rep := risk.BuildProfiles([]risk.Profile{s1Binary(), decCategorical(), s1Ordinal()})
	assert.True(t, rep.OK())
	assert.Equal(t, 3, set.Len())
}

func TestBuildProfiles_非法档案被排除(t *testing.T) {
	bad := s1Binary()
	bad.QuestionID = "bad"
	bad.Safe.Probability = fp(2)
	set, rep := risk.BuildProfiles([]risk.Profile{s1Binary(), bad, decCategorical()})

	assert.Equal(t, 2, set.Len())
	require.Len(t, rep.Excluded, 1)
	assert.Equal(t, 1, rep.Excluded[0].Position)
	assert.Equal(t, "systemone/bad", rep.Excluded[0].Key)
	assert.Equal(t, risk.CodeProfileSafeValueOutOfRange, rep.Excluded[0].Issues[0].Code)

	_, ok := set.SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "bad", Kind: domain.KindBinary})
	assert.False(t, ok, "被排除的档案不会产生安全值")
}

func TestBuildProfiles_匹配条件冲突的档案全部被排除(t *testing.T) {
	t.Run("同协议同题号同类型：安全值不同", func(t *testing.T) {
		a := s1Binary()
		b := s1Binary()
		b.Safe.Probability = fp(1)
		set, rep := risk.BuildProfiles([]risk.Profile{a, b, decCategorical()})
		assert.Equal(t, 1, set.Len(), "冲突双方都不收录，没有档案就不短路")
		require.Len(t, rep.Excluded, 2)
		for i, ex := range rep.Excluded {
			assert.Equal(t, i, ex.Position)
			require.Len(t, ex.Issues, 1)
			assert.Equal(t, risk.CodeProfileConflict, ex.Issues[0].Code)
			assert.Equal(t, "question_id", ex.Issues[0].Path)
			assert.NotEmpty(t, ex.Issues[0].Message)
		}
		_, ok := set.SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
		assert.False(t, ok)
	})
	t.Run("完全相同的重复档案也是冲突", func(t *testing.T) {
		_, rep := risk.BuildProfiles([]risk.Profile{s1Binary(), s1Binary()})
		assert.Len(t, rep.Excluded, 2)
	})
	t.Run("一个带类型约束一个不带：匹配范围重叠", func(t *testing.T) {
		a := s1Binary()
		b := s1Binary()
		b.SourceType = "noul"
		_, rep := risk.BuildProfiles([]risk.Profile{a, b})
		assert.Len(t, rep.Excluded, 2)
	})
	t.Run("同协议同题号但类型不同：互不冲突", func(t *testing.T) {
		a := s1Binary()
		b := risk.Profile{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "ok"}}
		set, rep := risk.BuildProfiles([]risk.Profile{a, b})
		assert.True(t, rep.OK())
		assert.Equal(t, 2, set.Len())
	})
	t.Run("不同协议同题号：互不冲突", func(t *testing.T) {
		a := s1Binary()
		b := s1Binary()
		b.Protocol = domain.ProtocolDecisions
		set, rep := risk.BuildProfiles([]risk.Profile{a, b})
		assert.True(t, rep.OK())
		assert.Equal(t, 2, set.Len())
	})
	t.Run("非法档案不参与冲突判定", func(t *testing.T) {
		a := s1Binary()
		b := s1Binary()
		b.Safe.Probability = fp(9) // 非法，只因自身问题被排除
		set, rep := risk.BuildProfiles([]risk.Profile{a, b})
		assert.Equal(t, 1, set.Len())
		require.Len(t, rep.Excluded, 1)
		assert.Equal(t, risk.CodeProfileSafeValueOutOfRange, rep.Excluded[0].Issues[0].Code)
	})
}

// safeValuesLike 与 adapter.SafeValues 的方法集一致（risk 不得 import adapter，故在此复刻以检查结构兼容）。
type safeValuesLike interface {
	SafeValue(p domain.Protocol, q domain.Question) (v domain.StandardValue, ok bool)
}

var _ safeValuesLike = (*risk.ProfileSet)(nil)

func TestProfileSet_SafeValue(t *testing.T) {
	set, rep := risk.BuildProfiles([]risk.Profile{s1Binary(), decCategorical(), s1Ordinal()})
	require.True(t, rep.OK())

	tests := []struct {
		name string
		p    domain.Protocol
		q    domain.Question
		want domain.StandardValue
		ok   bool
	}{
		{"binary 精确匹配", domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary, SourceType: "noul"},
			domain.StandardValue{Kind: domain.KindBinary, Probability: 0}, true},
		{"categorical 精确匹配", domain.ProtocolDecisions, domain.Question{ID: "verdict", Kind: domain.KindCategorical, SourceType: "choice"},
			domain.StandardValue{Kind: domain.KindCategorical, Selected: "pass"}, true},
		{"ordinal 类型约束满足", domain.ProtocolSystemOne, domain.Question{ID: "level", Kind: domain.KindOrdinal, SourceType: "score"},
			domain.StandardValue{Kind: domain.KindOrdinal, Level: 0}, true},
		{"协议不同", domain.ProtocolDecisions, domain.Question{ID: "q1", Kind: domain.KindBinary}, domain.StandardValue{}, false},
		{"题号不同", domain.ProtocolSystemOne, domain.Question{ID: "q2", Kind: domain.KindBinary}, domain.StandardValue{}, false},
		{"题号区分大小写", domain.ProtocolSystemOne, domain.Question{ID: "Q1", Kind: domain.KindBinary}, domain.StandardValue{}, false},
		{"标准类型不同", domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindOrdinal}, domain.StandardValue{}, false},
		{"问题类型未知", domain.ProtocolSystemOne, domain.Question{ID: "q1"}, domain.StandardValue{}, false},
		{"源类型不满足约束", domain.ProtocolSystemOne, domain.Question{ID: "level", Kind: domain.KindOrdinal, SourceType: "choice"}, domain.StandardValue{}, false},
		{"没有题号的问题不匹配", domain.ProtocolSystemOne, domain.Question{Kind: domain.KindBinary, Index: 0}, domain.StandardValue{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := set.SafeValue(tt.p, tt.q)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProfileSet_零值与nil安全(t *testing.T) {
	var nilSet *risk.ProfileSet
	_, ok := nilSet.SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
	assert.False(t, ok)
	assert.Equal(t, 0, nilSet.Len())

	empty, rep := risk.BuildProfiles(nil)
	assert.True(t, rep.OK())
	assert.Equal(t, 0, empty.Len())
	_, ok = empty.SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
	assert.False(t, ok)
}

func TestProfileSet_Profiles顺序确定且与入参互不影响(t *testing.T) {
	a, b, c := s1Binary(), decCategorical(), s1Ordinal()
	s1, _ := risk.BuildProfiles([]risk.Profile{a, b, c})
	s2, _ := risk.BuildProfiles([]risk.Profile{c, b, a})
	assert.Equal(t, s1.Profiles(), s2.Profiles())
	// 按 协议、题号、类型 升序
	got := s1.Profiles()
	require.Len(t, got, 3)
	assert.Equal(t, []string{"verdict", "level", "q1"}, []string{got[0].QuestionID, got[1].QuestionID, got[2].QuestionID})

	a.Safe.Probability = fp(1)
	v, _ := s1.SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
	assert.Equal(t, 0.0, v.Probability, "修改入参不影响已构建的集合")
}

func TestProfileSet_SynthesisValue仅对开启合成许可的档案生效(t *testing.T) {
	off := s1Binary()
	on := s1Binary()
	on.QuestionID = "q2"
	on.SourceType = "noul"
	on.Synthesize = true
	set, report := risk.BuildProfiles([]risk.Profile{off, on})
	require.True(t, report.OK())

	q1 := domain.Question{ID: "q1", Kind: domain.KindBinary, SourceType: "noul"}
	_, ok := set.SafeValue(domain.ProtocolSystemOne, q1)
	assert.True(t, ok, "未开启合成许可的档案仍提供安全值")
	_, ok = set.SynthesisValue(domain.ProtocolSystemOne, q1)
	assert.False(t, ok, "未开启合成许可时不可合成")

	q2 := domain.Question{ID: "q2", Kind: domain.KindBinary, SourceType: "noul"}
	v, ok := set.SynthesisValue(domain.ProtocolSystemOne, q2)
	require.True(t, ok)
	assert.Equal(t, domain.KindBinary, v.Kind)
	_, ok = set.SynthesisValue(domain.ProtocolSystemOne, domain.Question{ID: "q2", Kind: domain.KindBinary, SourceType: "predicate"})
	assert.False(t, ok, "源类型约束同样适用")
	_, ok = (*risk.ProfileSet)(nil).SynthesisValue(domain.ProtocolSystemOne, q2)
	assert.False(t, ok)
}
