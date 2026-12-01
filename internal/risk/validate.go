package risk

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/EquentR/delens/internal/domain"
)

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,62}$`)

// ValidateCategory 校验一个分类并返回全部问题（空表示合法）。每个问题有独立的错误码、
// 字段路径（与 JSON 字段名一致）与中文消息。入参不被改动。
func ValidateCategory(c Category) []Issue {
	var out []Issue
	add := func(is ...Issue) { out = append(out, is...) }

	if !codePattern.MatchString(c.Code) {
		add(issuef(CodeCategoryCodeInvalid, "code", "分类 code %q 不合法：须匹配 ^[a-z][a-z0-9_]{1,62}$", c.Code))
	}
	if strings.TrimSpace(c.Name) == "" {
		add(issuef(CodeCategoryNameEmpty, "name", "分类名称不能为空"))
	}
	if c.Inject && strings.TrimSpace(c.Criteria) == "" {
		add(issuef(CodeCategoryCriteriaEmpty, "criteria", "参与上游注入的分类判定标准不能为空"))
	}
	if c.AlwaysInject && !c.Inject {
		add(issuef(CodeCategoryAlwaysInjectWithoutInject, "always_inject", "未开启参与上游注入（inject）时不能开启无规则始终注入（always_inject）"))
	}
	if c.Degrade != DegradeOpen && c.Degrade != DegradeClose {
		add(issuef(CodeCategoryDegradeInvalid, "degrade", "降级策略 %q 不合法：只能是 open 或 close", c.Degrade))
	}

	kindOK := validKind(c.Kind)
	if !kindOK {
		add(issuef(CodeCategoryKindInvalid, "kind", "标准问题类型 %q 不合法：只能是 binary、categorical 或 ordinal", c.Kind))
	}

	var shape questionShape
	if kindOK {
		var is []Issue
		shape, is = validateQuestion(c)
		add(is...)
		add(validateOverrides(c, shape)...)
	}

	if c.Backfill != nil && kindOK {
		add(validateBackfill(c.Kind, *c.Backfill, shape)...)
	}
	return out
}

// questionShape 是通过校验的问题定义中后续检查需要的信息。
type questionShape struct {
	optionKeys map[string]bool // categorical：选项键集合
	levelCount int             // ordinal：等级数
}

func validateQuestion(c Category) (questionShape, []Issue) {
	var out []Issue
	var shape questionShape
	q := c.Question
	requireDef := c.Inject || c.Backfill != nil
	mismatch := func(field string) {
		out = append(out, issuef(CodeQuestionFieldMismatch, "question."+field, "%s 类型的问题定义不应包含 %s", c.Kind, field))
	}
	switch c.Kind {
	case domain.KindBinary:
		if len(q.Options) > 0 {
			mismatch("options")
		}
		if len(q.Levels) > 0 {
			mismatch("levels")
		}
	case domain.KindCategorical:
		if len(q.Levels) > 0 {
			mismatch("levels")
		}
		shape.optionKeys = map[string]bool{}
		if len(q.Options) == 0 {
			if requireDef {
				out = append(out, issuef(CodeCategoricalOptionsEmpty, "question.options", "categorical 分类的选项不能为空"))
			}
		} else {
			keys, is := checkOptions(q.Options, "question.options")
			out = append(out, is...)
			shape.optionKeys = keys
		}
	case domain.KindOrdinal:
		if len(q.Options) > 0 {
			mismatch("options")
		}
		shape.levelCount = len(q.Levels)
		if len(q.Levels) > 0 || requireDef {
			if n := len(q.Levels); n < MinOrdinalLevels || n > MaxOrdinalLevels {
				out = append(out, issuef(CodeOrdinalLevelsCountInvalid, "question.levels",
					"ordinal 等级数 %d 超出合法范围 %d–%d", n, MinOrdinalLevels, MaxOrdinalLevels))
			}
			out = append(out, checkLabels(q.Levels, "question.levels")...)
		}
	}
	return shape, out
}

// checkOptions 校验选项数量、值类型与序列化键唯一性，返回选项键集合（含重复项的键）。
func checkOptions(opts []Option, path string) (map[string]bool, []Issue) {
	var out []Issue
	if len(opts) > MaxCategoricalOptions {
		out = append(out, issuef(CodeCategoricalOptionsTooMany, path, "选项数 %d 超过上限 %d", len(opts), MaxCategoricalOptions))
	}
	keys := make(map[string]bool, len(opts))
	for i, o := range opts {
		p := indexPath(path, i) + ".value"
		k, err := OptionKey(o.Value)
		if err != nil {
			out = append(out, issuef(CodeCategoricalOptionValueInvalid, p, "选项值不合法：%v", err))
			continue
		}
		if keys[k] {
			out = append(out, issuef(CodeCategoricalOptionKeyDuplicate, p, "选项值 %s 序列化后的键 %q 与前面的选项重复（布尔 true 与字符串 \"true\" 视为同一个键）", describeValue(o.Value), k))
			continue
		}
		keys[k] = true
	}
	return keys, out
}

func checkLabels(levels []Level, path string) []Issue {
	var out []Issue
	for i, l := range levels {
		if strings.TrimSpace(l.Label) == "" {
			out = append(out, issuef(CodeOrdinalLevelLabelEmpty, indexPath(path, i)+".label", "第 %d 个等级的标签不能为空", i))
		}
	}
	return out
}

func indexPath(base string, i int) string { return base + "[" + strconv.Itoa(i) + "]" }

func validateOverrides(c Category, shape questionShape) []Issue {
	var out []Issue
	protos := make([]string, 0, len(c.Overrides))
	for p := range c.Overrides {
		protos = append(protos, string(p))
	}
	sort.Strings(protos)

	for _, ps := range protos {
		p := domain.Protocol(ps)
		o := c.Overrides[p]
		base := "overrides." + ps
		if !knownProtocols[p] {
			out = append(out, issuef(CodeOverrideProtocolUnknown, base, "逐协议覆盖引用了未知协议 %q", ps))
			continue
		}
		mismatch := func(field string) {
			out = append(out, issuef(CodeOverrideFieldMismatch, base+"."+field, "%s 类型的分类覆盖不应包含 %s", c.Kind, field))
		}
		switch c.Kind {
		case domain.KindBinary:
			if len(o.Options) > 0 {
				mismatch("options")
			}
			if len(o.Levels) > 0 {
				mismatch("levels")
			}
		case domain.KindCategorical:
			if len(o.Levels) > 0 {
				mismatch("levels")
			}
			if len(o.Options) > 0 {
				keys, is := checkOptions(o.Options, base+".options")
				out = append(out, is...)
				if len(is) == 0 && shape.optionKeys != nil && !sameKeys(keys, shape.optionKeys) {
					out = append(out, issuef(CodeOverrideOptionsMismatch, base+".options",
						"覆盖后的选项集合必须与中立定义一致（可调整顺序与描述，不可增删选项）"))
				}
			}
		case domain.KindOrdinal:
			if len(o.Options) > 0 {
				mismatch("options")
			}
			if len(o.Levels) > 0 {
				if len(o.Levels) != shape.levelCount {
					out = append(out, issuef(CodeOverrideLevelsCountMismatch, base+".levels",
						"覆盖的等级数 %d 与中立定义的等级数 %d 不一致", len(o.Levels), shape.levelCount))
				}
				out = append(out, checkLabels(o.Levels, base+".levels")...)
			}
		}
	}
	return out
}

func sameKeys(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func validateBackfill(kind domain.QuestionKind, b Backfill, shape questionShape) []Issue {
	var out []Issue
	out = append(out, validateTrigger(kind, b.Trigger, shape)...)
	out = append(out, validateTarget(b.Target)...)
	out = append(out, validateTemplate(kind, b.HighRisk, "backfill.high_risk", shape)...)
	out = append(out, validateTemplate(kind, b.Safe, "backfill.safe", shape)...)
	return out
}

func validateTrigger(kind domain.QuestionKind, t Trigger, shape questionShape) []Issue {
	const base = "backfill.trigger"
	var out []Issue
	extra := func(field string) {
		out = append(out, issuef(CodeBackfillTriggerMismatch, base+"."+field, "%s 类型分类的触发条件不应设置 %s", kind, field))
	}
	switch kind {
	case domain.KindBinary:
		if len(t.Values) > 0 {
			extra("values")
		}
		if t.MinLevel != nil {
			extra("min_level")
		}
		if t.MinProbability == nil {
			out = append(out, issuef(CodeBackfillTriggerMissing, base, "binary 分类的触发条件缺少 min_probability"))
		} else if p := *t.MinProbability; math.IsNaN(p) || p < 0 || p > 1 {
			out = append(out, issuef(CodeBackfillTriggerOutOfRange, base+".min_probability", "触发阈值 %v 不在 [0,1] 内", p))
		}
	case domain.KindCategorical:
		if t.MinProbability != nil {
			extra("min_probability")
		}
		if t.MinLevel != nil {
			extra("min_level")
		}
		if len(t.Values) == 0 {
			out = append(out, issuef(CodeBackfillTriggerMissing, base, "categorical 分类的触发条件缺少 values"))
		}
		seen := map[string]bool{}
		for i, v := range t.Values {
			p := indexPath(base+".values", i)
			k, err := OptionKey(v)
			if err != nil || (shape.optionKeys != nil && !shape.optionKeys[k]) {
				out = append(out, issuef(CodeBackfillTriggerValueUnknown, p, "触发值 %s 不是该分类的选项", describeValue(v)))
				continue
			}
			if seen[k] {
				out = append(out, issuef(CodeBackfillTriggerValueDuplicate, p, "触发值 %s 重复", describeValue(v)))
				continue
			}
			seen[k] = true
		}
	case domain.KindOrdinal:
		if t.MinProbability != nil {
			extra("min_probability")
		}
		if len(t.Values) > 0 {
			extra("values")
		}
		if t.MinLevel == nil {
			out = append(out, issuef(CodeBackfillTriggerMissing, base, "ordinal 分类的触发条件缺少 min_level"))
		} else if l := *t.MinLevel; l < 0 || l >= shape.levelCount {
			out = append(out, issuef(CodeBackfillTriggerOutOfRange, base+".min_level", "触发等级 %d 不在 [0,%d] 内", l, shape.levelCount-1))
		}
	}
	return out
}

func validateTarget(s Selector) []Issue {
	const path = "backfill.target.id"
	if !validIdentifier(s.ID) {
		return []Issue{issuef(CodeBackfillTargetInvalid, path,
			"目标问题选择器 %q 不合法：须非空、不含首尾空白与控制字符、不超过 %d 个字符", s.ID, MaxSelectorLength)}
	}
	if domain.IsInjectedID(s.ID) {
		return []Issue{issuef(CodeBackfillTargetInjected, path,
			"目标问题选择器 %q 位于注入题命名空间 %s：回填只能作用于调用方问题", s.ID, domain.InjectedPrefix)}
	}
	return nil
}

// validIdentifier 校验题号/name 的格式：非空、无首尾空白、无控制字符、长度受限。
func validIdentifier(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > MaxSelectorLength || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateTemplate(kind domain.QuestionKind, v Value, path string, shape questionShape) []Issue {
	if v.IsZero() {
		return []Issue{issuef(CodeBackfillValueMissing, path, "%s 缺失", path)}
	}
	out, present := valueShape(v, kind, path, CodeBackfillValueMissing, CodeBackfillValueMismatch)
	if !present {
		return out
	}
	switch kind {
	case domain.KindBinary:
		if p := *v.Probability; math.IsNaN(p) || p < 0 || p > 1 {
			out = append(out, issuef(CodeBackfillValueOutOfRange, path+".probability", "概率 %v 不在 [0,1] 内", p))
		}
	case domain.KindCategorical:
		k, err := OptionKey(v.Selected)
		if err != nil || (shape.optionKeys != nil && !shape.optionKeys[k]) {
			out = append(out, issuef(CodeBackfillValueUnknownOption, path+".selected", "选中值 %s 不是该分类的选项", describeValue(v.Selected)))
		}
	case domain.KindOrdinal:
		if l := *v.Level; l < 0 || l >= shape.levelCount {
			out = append(out, issuef(CodeBackfillValueOutOfRange, path+".level", "等级 %d 不在 [0,%d] 内", l, shape.levelCount-1))
		}
	}
	return out
}
