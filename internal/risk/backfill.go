package risk

import (
	"errors"
	"fmt"
	"math"

	"github.com/EquentR/delens/internal/domain"
)

// Backfill 是显式回填映射（ADR-0005 附录 A.1）：协议无关，不含任何协议字段名。
// 触发时由协议插件把模板渲染为目标协议答案，覆盖选择器指向的调用方问题的答案；
// 未触发时调用方答案逐字不变。分类 code 即所属 Category.Code，不在此重复。
type Backfill struct {
	// Trigger 是触发条件，按分类的标准类型取其一。
	Trigger Trigger `json:"trigger"`
	// Target 指向调用方请求中的问题。
	Target Selector `json:"target"`
	// HighRisk 是高风险值模板；Safe 是安全值模板。均以标准层值表示。
	HighRisk Value `json:"high_risk"`
	Safe     Value `json:"safe"`
}

// Trigger 是回填的触发条件，只能设置与分类标准类型对应的一个字段：
//   - binary：MinProbability，概率不低于该阈值触发（0..1）；
//   - categorical：Values，选中值属于该集合触发（string 或 bool，须是分类的选项）；
//   - ordinal：MinLevel，选中等级不低于该等级触发（0..等级数-1）。
type Trigger struct {
	MinProbability *float64 `json:"min_probability,omitempty"`
	Values         []any    `json:"values,omitempty"`
	MinLevel       *int     `json:"min_level,omitempty"`
}

// ErrResultMismatch 表示标准层结果与分类不符：类型不同、缺少载荷、选中值不在选项内或等级数不一致。
// 与 ErrMalformedDistribution 一样，调用方应按该分类的降级策略处理（ADR-0007 第 4 条）。
var ErrResultMismatch = errors.New("标准层结果与分类不符")

// Triggered 判断分类上某个问题的标准层结果是否满足回填触发条件。
// ordinal 的"选中等级"取概率最高的等级，并列取较高等级（OD-11），与 SelectedScore 无关。
// 结果异常（类型不符、概率分布不合法等）返回错误，由调用方按降级策略处理。
func (c Category) Triggered(r domain.StandardResult) (bool, error) {
	if c.Backfill == nil {
		return false, fmt.Errorf("%w：分类 %q 没有回填映射", ErrResultMismatch, c.Code)
	}
	if r.Kind != c.Kind {
		return false, fmt.Errorf("%w：分类类型 %s，结果类型 %q", ErrResultMismatch, c.Kind, r.Kind)
	}
	t := c.Backfill.Trigger
	switch c.Kind {
	case domain.KindBinary:
		if r.Binary == nil || t.MinProbability == nil {
			return false, fmt.Errorf("%w：缺少 binary 载荷或触发阈值", ErrResultMismatch)
		}
		p := r.Binary.Probability
		if math.IsNaN(p) || p < 0 || p > 1 {
			return false, fmt.Errorf("%w：概率 %v 不在 [0,1] 内", ErrMalformedDistribution, p)
		}
		return p >= *t.MinProbability, nil

	case domain.KindCategorical:
		if r.Categorical == nil {
			return false, fmt.Errorf("%w：缺少 categorical 载荷", ErrResultMismatch)
		}
		if _, err := NormalizeMap(r.Categorical.Probabilities); err != nil {
			return false, err
		}
		key, err := OptionKey(r.Categorical.SelectedValue)
		if err != nil {
			return false, fmt.Errorf("%w：选中值不合法：%v", ErrResultMismatch, err)
		}
		known := false
		for _, o := range c.Question.Options {
			if k, err := OptionKey(o.Value); err == nil && k == key {
				known = true
				break
			}
		}
		if !known {
			return false, fmt.Errorf("%w：选中值 %q 不是该分类的选项", ErrResultMismatch, key)
		}
		for _, v := range t.Values {
			if k, err := OptionKey(v); err == nil && k == key {
				return true, nil
			}
		}
		return false, nil

	case domain.KindOrdinal:
		if r.Ordinal == nil || t.MinLevel == nil {
			return false, fmt.Errorf("%w：缺少 ordinal 载荷或触发等级", ErrResultMismatch)
		}
		if r.Ordinal.LevelCount != len(c.Question.Levels) {
			return false, fmt.Errorf("%w：结果等级数 %d 与分类等级数 %d 不一致", ErrResultMismatch, r.Ordinal.LevelCount, len(c.Question.Levels))
		}
		probs, err := LevelProbabilities(r.Ordinal.Probabilities, r.Ordinal.LevelCount)
		if err != nil {
			return false, err
		}
		norm, err := Normalize(probs)
		if err != nil {
			return false, err
		}
		return Argmax(norm) >= *t.MinLevel, nil
	}
	return false, fmt.Errorf("%w：未知的分类类型 %q", ErrResultMismatch, c.Kind)
}

// Selector 是目标问题选择器：System One 题号或 Decisions 的 name，精确匹配。
// 回填只能作用于调用方问题，因此不得指向注入命名空间。
// Kind 为可选的目标题标准类型；为空时默认沿用所属分类的 Kind（向后兼容存量配置）。
type Selector struct {
	ID   string              `json:"id"`
	Kind domain.QuestionKind `json:"kind,omitempty"`
}

// EffectiveTargetKind 返回回填目标生效的标准问题类型；未显式声明时回落为源分类类型 sourceKind。
func (b Backfill) EffectiveTargetKind(sourceKind domain.QuestionKind) domain.QuestionKind {
	if b.Target.Kind != "" {
		return b.Target.Kind
	}
	return sourceKind
}

// EffectiveBackfillTargetKind 返回分类回填目标生效的标准问题类型；无回填或未声明目标类型时返回分类自身 Kind。
func (c Category) EffectiveBackfillTargetKind() domain.QuestionKind {
	if c.Backfill == nil {
		return c.Kind
	}
	return c.Backfill.EffectiveTargetKind(c.Kind)
}
