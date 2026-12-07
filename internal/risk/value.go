package risk

import (
	"fmt"
	"math"

	"github.com/EquentR/delens/internal/domain"
)

// Value 是以标准层表示的一个取值，用于回填的高风险/安全值模板与问题档案的安全值。
// 类型由所属回填目标（target.kind，省略时沿用分类 Kind）或问题档案的 Kind 决定，且只能设置与之对应的一个字段：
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

type valueErrorCodes struct {
	missing     Code
	mismatch    Code
	outOfRange  Code
	typeInvalid Code
}

// validateTargetValue 按目标题标准类型 kind 校验调用方目标值模板（问题档案安全值与回填高风险/安全值共用）。
// 因调用方题目的选项集合与等级总数在静态配置期不可知，categorical 校验非空 string/bool，ordinal 校验 0..MaxOrdinalLevels-1，
// 运行时由协议插件 Render 对照实际请求题定义做精确校验。
func validateTargetValue(kind domain.QuestionKind, v Value, path, label string, codes valueErrorCodes) []Issue {
	if v.IsZero() {
		return []Issue{issuef(codes.missing, path, "%s缺失", label)}
	}
	out, present := valueShape(v, kind, path, codes.missing, codes.mismatch)
	if !present {
		return out
	}
	switch kind {
	case domain.KindBinary:
		if p := *v.Probability; math.IsNaN(p) || p < 0 || p > 1 {
			out = append(out, issuef(codes.outOfRange, path+".probability", "%s概率 %v 不在 [0,1] 内", label, p))
		}
	case domain.KindCategorical:
		switch s := v.Selected.(type) {
		case string:
			if s == "" {
				out = append(out, issuef(codes.outOfRange, path+".selected", "%s选中值不能为空字符串", label))
			}
		case bool:
		default:
			out = append(out, issuef(codes.typeInvalid, path+".selected", "%s选中值类型 %T 不受支持，只能是字符串或布尔", label, v.Selected))
		}
	case domain.KindOrdinal:
		if l := *v.Level; l < 0 || l >= MaxOrdinalLevels {
			out = append(out, issuef(codes.outOfRange, path+".level", "%s等级 %d 不在 [0,%d] 内", label, l, MaxOrdinalLevels-1))
		}
	}
	return out
}

func describeValue(v any) string { return fmt.Sprintf("%v", v) }
