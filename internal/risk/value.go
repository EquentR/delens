package risk

import (
	"fmt"

	"github.com/EquentR/delens/internal/domain"
)

// Value 是以标准层表示的一个取值，用于回填的高风险/安全值模板与问题档案的安全值。
// 类型由所属分类/档案的 Kind 决定，且只能设置与之对应的一个字段：
// binary 用 Probability，categorical 用 Selected（string 或 bool），ordinal 用 Level（从 0 开始）。
type Value struct {
	Probability *float64 `json:"probability,omitempty"`
	Selected    any      `json:"selected,omitempty"`
	Level       *int     `json:"level,omitempty"`
}

// IsZero 报告 Value 是否一个字段都没有设置。
func (v Value) IsZero() bool { return v.Probability == nil && v.Selected == nil && v.Level == nil }

// Standard 把 Value 转为 domain.StandardValue。Value 应已通过校验；缺失的字段取零值。
func (v Value) Standard(kind domain.QuestionKind) domain.StandardValue {
	out := domain.StandardValue{Kind: kind}
	if v.Probability != nil {
		out.Probability = *v.Probability
	}
	out.Selected = v.Selected
	if v.Level != nil {
		out.Level = *v.Level
	}
	return out
}

// valueShape 校验 Value 的字段与 kind 相符：缺少必需字段与带有无关字段分别给出 missing / mismatch。
// 返回的 present 表示必需字段已设置，可继续做值域检查。
func valueShape(v Value, kind domain.QuestionKind, path string, missing, mismatch Code) (issues []Issue, present bool) {
	extra := func(name string) {
		issues = append(issues, issuef(mismatch, path+"."+name, "%s 类型的值不应设置 %s 字段", kind, name))
	}
	need := func(name string) {
		issues = append(issues, issuef(missing, path+"."+name, "%s 类型的值缺少必需的 %s 字段", kind, name))
	}
	switch kind {
	case domain.KindBinary:
		if v.Selected != nil {
			extra("selected")
		}
		if v.Level != nil {
			extra("level")
		}
		if v.Probability == nil {
			need("probability")
		}
		present = v.Probability != nil
	case domain.KindCategorical:
		if v.Probability != nil {
			extra("probability")
		}
		if v.Level != nil {
			extra("level")
		}
		if v.Selected == nil {
			need("selected")
		}
		present = v.Selected != nil
	case domain.KindOrdinal:
		if v.Probability != nil {
			extra("probability")
		}
		if v.Selected != nil {
			extra("selected")
		}
		if v.Level == nil {
			need("level")
		}
		present = v.Level != nil
	}
	return issues, present
}

func describeValue(v any) string { return fmt.Sprintf("%v", v) }
