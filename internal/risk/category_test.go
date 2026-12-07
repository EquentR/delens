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

func fp(f float64) *float64 { return &f }
func ip(i int) *int         { return &i }

func validBinary() risk.Category {
	return risk.Category{
		Code:     "fraud_risk",
		Name:     "欺诈风险",
		Criteria: "判断内容是否涉及欺诈",
		Enabled:  true,
		Inject:   true,
		Priority: 10,
		Degrade:  risk.DegradeClose,
		Kind:     domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: fp(0.8)},
			Target:   risk.Selector{ID: "caller_q1"},
			HighRisk: risk.Value{Probability: fp(1)},
			Safe:     risk.Value{Probability: fp(0)},
		},
	}
}

func validCategorical() risk.Category {
	return risk.Category{
		Code:     "topic_class",
		Name:     "主题分类",
		Criteria: "判断内容所属主题",
		Enabled:  true,
		Inject:   true,
		Priority: 5,
		Degrade:  risk.DegradeOpen,
		Kind:     domain.KindCategorical,
		Question: risk.QuestionDef{Options: []risk.Option{
			{Value: "safe", Description: "安全"},
			{Value: "scam", Description: "诈骗"},
			{Value: true, Description: "布尔选项"},
		}},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{Values: []any{"scam", true}},
			Target:   risk.Selector{ID: "caller_q2"},
			HighRisk: risk.Value{Selected: "scam"},
			Safe:     risk.Value{Selected: "safe"},
		},
	}
}

func validOrdinal() risk.Category {
	return risk.Category{
		Code:     "severity",
		Name:     "严重程度",
		Criteria: "评估内容的严重程度",
		Enabled:  true,
		Inject:   true,
		Priority: 1,
		Degrade:  risk.DegradeOpen,
		Kind:     domain.KindOrdinal,
		Question: risk.QuestionDef{Levels: []risk.Level{
			{Label: "无"}, {Label: "轻微"}, {Label: "中等", Description: "需关注"}, {Label: "严重"},
		}},
		Overrides: map[domain.Protocol]risk.Override{
			domain.ProtocolDecisions: {Levels: []risk.Level{
				{Label: "none"}, {Label: "low"}, {Label: "medium"}, {Label: "high"},
			}},
		},
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinLevel: ip(2)},
			Target:   risk.Selector{ID: "caller_q3"},
			HighRisk: risk.Value{Level: ip(3)},
			Safe:     risk.Value{Level: ip(0)},
		},
	}
}

func levels(n int) []risk.Level {
	out := make([]risk.Level, n)
	for i := range out {
		out[i] = risk.Level{Label: "L" + string(rune('A'+i))}
	}
	return out
}

func options(n int) []risk.Option {
	out := make([]risk.Option, n)
	for i := range out {
		out[i] = risk.Option{Value: "opt_" + strings.Repeat("x", i/26) + string(rune('a'+i%26))}
	}
	return out
}

// categoryCase 是校验矩阵中的一个用例：对合法基线做一处破坏，期望出现指定错误码与字段路径。
type categoryCase struct {
	name   string
	base   func() risk.Category
	mutate func(c *risk.Category)
	code   risk.Code
	path   string
}

func categoryCases() []categoryCase {
	override := func(c *risk.Category, o risk.Override) {
		c.Overrides = map[domain.Protocol]risk.Override{domain.ProtocolDecisions: o}
	}
	return []categoryCase{
		// code
		{"code 为空", validBinary, func(c *risk.Category) { c.Code = "" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 含大写", validBinary, func(c *risk.Category) { c.Code = "Fraud" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 以数字开头", validBinary, func(c *risk.Category) { c.Code = "9lives" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 只有一个字符", validBinary, func(c *risk.Category) { c.Code = "a" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 含连字符", validBinary, func(c *risk.Category) { c.Code = "has-dash" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 以下划线开头", validBinary, func(c *risk.Category) { c.Code = "_x" }, risk.CodeCategoryCodeInvalid, "code"},
		{"code 超过 63 字符", validBinary, func(c *risk.Category) { c.Code = "a" + strings.Repeat("b", 63) }, risk.CodeCategoryCodeInvalid, "code"},
		// 基本字段
		{"名称为空白", validBinary, func(c *risk.Category) { c.Name = "  " }, risk.CodeCategoryNameEmpty, "name"},
		{"判定标准为空白", validBinary, func(c *risk.Category) { c.Criteria = "\t" }, risk.CodeCategoryCriteriaEmpty, "criteria"},
		{"未开启参与注入却开启始终注入", validBinary, func(c *risk.Category) { c.Inject = false; c.AlwaysInject = true }, risk.CodeCategoryAlwaysInjectWithoutInject, "always_inject"},
		{"降级策略为空", validBinary, func(c *risk.Category) { c.Degrade = "" }, risk.CodeCategoryDegradeInvalid, "degrade"},
		{"降级策略非法", validBinary, func(c *risk.Category) { c.Degrade = "fail-open" }, risk.CodeCategoryDegradeInvalid, "degrade"},
		{"标准问题类型为空", validBinary, func(c *risk.Category) { c.Kind = "" }, risk.CodeCategoryKindInvalid, "kind"},
		{"标准问题类型非法", validBinary, func(c *risk.Category) { c.Kind = "noul" }, risk.CodeCategoryKindInvalid, "kind"},
		// 问题定义与类型相符
		{"binary 带选项", validBinary, func(c *risk.Category) { c.Question.Options = options(2) }, risk.CodeQuestionFieldMismatch, "question.options"},
		{"binary 带等级", validBinary, func(c *risk.Category) { c.Question.Levels = levels(2) }, risk.CodeQuestionFieldMismatch, "question.levels"},
		{"categorical 带等级", validCategorical, func(c *risk.Category) { c.Question.Levels = levels(2) }, risk.CodeQuestionFieldMismatch, "question.levels"},
		{"ordinal 带选项", validOrdinal, func(c *risk.Category) { c.Question.Options = options(2) }, risk.CodeQuestionFieldMismatch, "question.options"},
		// ordinal 等级
		{"ordinal 等级数为 1", validOrdinal, func(c *risk.Category) { c.Question.Levels = levels(1) }, risk.CodeOrdinalLevelsCountInvalid, "question.levels"},
		{"ordinal 等级数为 0", validOrdinal, func(c *risk.Category) { c.Question.Levels = nil }, risk.CodeOrdinalLevelsCountInvalid, "question.levels"},
		{"ordinal 等级数为 11", validOrdinal, func(c *risk.Category) { c.Question.Levels = levels(11) }, risk.CodeOrdinalLevelsCountInvalid, "question.levels"},
		{"ordinal 等级标签为空", validOrdinal, func(c *risk.Category) { c.Question.Levels[1].Label = " " }, risk.CodeOrdinalLevelLabelEmpty, "question.levels[1].label"},
		// categorical 选项
		{"categorical 选项为空", validCategorical, func(c *risk.Category) {
			c.Question.Options = nil
			c.Backfill.Trigger.Values = nil
		}, risk.CodeCategoricalOptionsEmpty, "question.options"},
		{"categorical 选项超过 255", validCategorical, func(c *risk.Category) { c.Question.Options = options(256) }, risk.CodeCategoricalOptionsTooMany, "question.options"},
		{"选项值为数字", validCategorical, func(c *risk.Category) { c.Question.Options[1].Value = 5 }, risk.CodeCategoricalOptionValueInvalid, "question.options[1].value"},
		{"选项值为空字符串", validCategorical, func(c *risk.Category) { c.Question.Options[1].Value = "" }, risk.CodeCategoricalOptionValueInvalid, "question.options[1].value"},
		{"选项值为 nil", validCategorical, func(c *risk.Category) { c.Question.Options[0].Value = nil }, risk.CodeCategoricalOptionValueInvalid, "question.options[0].value"},
		{"选项键重复：字符串相同", validCategorical, func(c *risk.Category) { c.Question.Options[1].Value = "safe" }, risk.CodeCategoricalOptionKeyDuplicate, "question.options[1].value"},
		{"选项键重复：布尔 true 与字符串 \"true\"", validCategorical, func(c *risk.Category) {
			c.Question.Options = []risk.Option{{Value: true}, {Value: "true"}}
			c.Backfill.Trigger.Values = []any{true}
			c.Backfill.HighRisk.Selected = true
			c.Backfill.Safe.Selected = true
		}, risk.CodeCategoricalOptionKeyDuplicate, "question.options[1].value"},
		{"选项键重复：字符串 \"false\" 在布尔 false 之后", validCategorical, func(c *risk.Category) {
			c.Question.Options = []risk.Option{{Value: false}, {Value: "false"}}
			c.Backfill.Trigger.Values = []any{false}
			c.Backfill.HighRisk.Selected = false
			c.Backfill.Safe.Selected = false
		}, risk.CodeCategoricalOptionKeyDuplicate, "question.options[1].value"},
		// 逐协议覆盖
		{"覆盖的协议未知", validOrdinal, func(c *risk.Category) {
			c.Overrides["openai-next"] = risk.Override{Levels: levels(4)}
		}, risk.CodeOverrideProtocolUnknown, "overrides.openai-next"},
		{"binary 覆盖带选项", validBinary, func(c *risk.Category) {
			override(c, risk.Override{Options: options(2)})
		}, risk.CodeOverrideFieldMismatch, "overrides.decisions.options"},
		{"binary 覆盖带等级", validBinary, func(c *risk.Category) {
			override(c, risk.Override{Levels: levels(2)})
		}, risk.CodeOverrideFieldMismatch, "overrides.decisions.levels"},
		{"categorical 覆盖带等级", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Levels: levels(2)})
		}, risk.CodeOverrideFieldMismatch, "overrides.decisions.levels"},
		{"ordinal 覆盖带选项", validOrdinal, func(c *risk.Category) {
			override(c, risk.Override{Options: options(2)})
		}, risk.CodeOverrideFieldMismatch, "overrides.decisions.options"},
		{"ordinal 覆盖的等级数与中立定义不一致", validOrdinal, func(c *risk.Category) {
			override(c, risk.Override{Levels: levels(3)})
		}, risk.CodeOverrideLevelsCountMismatch, "overrides.decisions.levels"},
		{"覆盖的等级标签为空", validOrdinal, func(c *risk.Category) {
			o := risk.Override{Levels: levels(4)}
			o.Levels[0].Label = ""
			override(c, o)
		}, risk.CodeOrdinalLevelLabelEmpty, "overrides.decisions.levels[0].label"},
		{"覆盖的选项缺少中立选项", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Options: []risk.Option{{Value: "safe"}, {Value: "scam"}}})
		}, risk.CodeOverrideOptionsMismatch, "overrides.decisions.options"},
		{"覆盖的选项多出中立之外的选项", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Options: []risk.Option{{Value: "safe"}, {Value: "scam"}, {Value: true}, {Value: "extra"}}})
		}, risk.CodeOverrideOptionsMismatch, "overrides.decisions.options"},
		{"覆盖的选项换了一个选项", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Options: []risk.Option{{Value: "safe"}, {Value: "scam"}, {Value: "other"}}})
		}, risk.CodeOverrideOptionsMismatch, "overrides.decisions.options"},
		{"覆盖的选项值非法", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Options: []risk.Option{{Value: "safe"}, {Value: 3}, {Value: true}}})
		}, risk.CodeCategoricalOptionValueInvalid, "overrides.decisions.options[1].value"},
		{"覆盖的选项键重复", validCategorical, func(c *risk.Category) {
			override(c, risk.Override{Options: []risk.Option{{Value: "safe"}, {Value: "scam"}, {Value: true}, {Value: "true"}}})
		}, risk.CodeCategoricalOptionKeyDuplicate, "overrides.decisions.options[3].value"},
		// 触发条件
		{"binary 缺少触发阈值", validBinary, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = nil }, risk.CodeBackfillTriggerMissing, "backfill.trigger"},
		{"categorical 缺少触发集合", validCategorical, func(c *risk.Category) { c.Backfill.Trigger.Values = nil }, risk.CodeBackfillTriggerMissing, "backfill.trigger"},
		{"ordinal 缺少触发等级", validOrdinal, func(c *risk.Category) { c.Backfill.Trigger.MinLevel = nil }, risk.CodeBackfillTriggerMissing, "backfill.trigger"},
		{"binary 触发条件带集合", validBinary, func(c *risk.Category) { c.Backfill.Trigger.Values = []any{"a"} }, risk.CodeBackfillTriggerMismatch, "backfill.trigger.values"},
		{"binary 触发条件带等级", validBinary, func(c *risk.Category) { c.Backfill.Trigger.MinLevel = ip(1) }, risk.CodeBackfillTriggerMismatch, "backfill.trigger.min_level"},
		{"categorical 触发条件带阈值", validCategorical, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = fp(0.5) }, risk.CodeBackfillTriggerMismatch, "backfill.trigger.min_probability"},
		{"ordinal 触发条件带阈值", validOrdinal, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = fp(0.5) }, risk.CodeBackfillTriggerMismatch, "backfill.trigger.min_probability"},
		{"binary 阈值大于 1", validBinary, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = fp(1.5) }, risk.CodeBackfillTriggerOutOfRange, "backfill.trigger.min_probability"},
		{"binary 阈值为负", validBinary, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = fp(-0.1) }, risk.CodeBackfillTriggerOutOfRange, "backfill.trigger.min_probability"},
		{"binary 阈值为 NaN", validBinary, func(c *risk.Category) { c.Backfill.Trigger.MinProbability = fp(math.NaN()) }, risk.CodeBackfillTriggerOutOfRange, "backfill.trigger.min_probability"},
		{"ordinal 触发等级为负", validOrdinal, func(c *risk.Category) { c.Backfill.Trigger.MinLevel = ip(-1) }, risk.CodeBackfillTriggerOutOfRange, "backfill.trigger.min_level"},
		{"ordinal 触发等级等于等级数", validOrdinal, func(c *risk.Category) { c.Backfill.Trigger.MinLevel = ip(4) }, risk.CodeBackfillTriggerOutOfRange, "backfill.trigger.min_level"},
		{"categorical 触发值不在选项内", validCategorical, func(c *risk.Category) { c.Backfill.Trigger.Values = []any{"scam", "ghost"} }, risk.CodeBackfillTriggerValueUnknown, "backfill.trigger.values[1]"},
		{"categorical 触发值类型非法", validCategorical, func(c *risk.Category) { c.Backfill.Trigger.Values = []any{7} }, risk.CodeBackfillTriggerValueUnknown, "backfill.trigger.values[0]"},
		{"categorical 触发值重复", validCategorical, func(c *risk.Category) { c.Backfill.Trigger.Values = []any{"scam", "scam"} }, risk.CodeBackfillTriggerValueDuplicate, "backfill.trigger.values[1]"},
		// 高风险值 / 安全值模板
		{"高风险值缺失", validBinary, func(c *risk.Category) { c.Backfill.HighRisk = risk.Value{} }, risk.CodeBackfillValueMissing, "backfill.high_risk"},
		{"安全值缺失", validCategorical, func(c *risk.Category) { c.Backfill.Safe = risk.Value{} }, risk.CodeBackfillValueMissing, "backfill.safe"},
		{"binary 值缺少概率", validBinary, func(c *risk.Category) { c.Backfill.Safe = risk.Value{Level: ip(0)} }, risk.CodeBackfillValueMissing, "backfill.safe.probability"},
		{"binary 值带等级", validBinary, func(c *risk.Category) { c.Backfill.HighRisk.Level = ip(1) }, risk.CodeBackfillValueMismatch, "backfill.high_risk.level"},
		{"binary 值带选中值", validBinary, func(c *risk.Category) { c.Backfill.HighRisk.Selected = "x" }, risk.CodeBackfillValueMismatch, "backfill.high_risk.selected"},
		{"categorical 值带概率", validCategorical, func(c *risk.Category) { c.Backfill.Safe.Probability = fp(0.5) }, risk.CodeBackfillValueMismatch, "backfill.safe.probability"},
		{"ordinal 值带选中值", validOrdinal, func(c *risk.Category) { c.Backfill.Safe.Selected = "x" }, risk.CodeBackfillValueMismatch, "backfill.safe.selected"},
		{"binary 值概率大于 1", validBinary, func(c *risk.Category) { c.Backfill.HighRisk.Probability = fp(1.2) }, risk.CodeBackfillValueOutOfRange, "backfill.high_risk.probability"},
		{"binary 值概率为负", validBinary, func(c *risk.Category) { c.Backfill.Safe.Probability = fp(-0.5) }, risk.CodeBackfillValueOutOfRange, "backfill.safe.probability"},
		{"binary 值概率为 NaN", validBinary, func(c *risk.Category) { c.Backfill.HighRisk.Probability = fp(math.NaN()) }, risk.CodeBackfillValueOutOfRange, "backfill.high_risk.probability"},
		{"binary 值概率为正无穷", validBinary, func(c *risk.Category) { c.Backfill.HighRisk.Probability = fp(math.Inf(1)) }, risk.CodeBackfillValueOutOfRange, "backfill.high_risk.probability"},
		{"binary 值概率为负无穷", validBinary, func(c *risk.Category) { c.Backfill.Safe.Probability = fp(math.Inf(-1)) }, risk.CodeBackfillValueOutOfRange, "backfill.safe.probability"},
		{"目标题类型非法且模板零值时同时报告缺失", validBinary, func(c *risk.Category) {
			c.Backfill.Target.Kind = "unknown"
			c.Backfill.HighRisk = risk.Value{}
			c.Backfill.Safe = risk.Value{}
		}, risk.CodeBackfillValueMissing, "backfill.high_risk"},
		{"ordinal 值等级超过最大等级上限", validOrdinal, func(c *risk.Category) { c.Backfill.HighRisk.Level = ip(risk.MaxOrdinalLevels) }, risk.CodeBackfillValueOutOfRange, "backfill.high_risk.level"},
		{"ordinal 值等级为负", validOrdinal, func(c *risk.Category) { c.Backfill.Safe.Level = ip(-1) }, risk.CodeBackfillValueOutOfRange, "backfill.safe.level"},
		{"categorical 选中值为空字符串", validCategorical, func(c *risk.Category) { c.Backfill.HighRisk.Selected = "" }, risk.CodeBackfillValueOutOfRange, "backfill.high_risk.selected"},
		{"categorical 选中值类型非法", validCategorical, func(c *risk.Category) { c.Backfill.Safe.Selected = 9 }, risk.CodeBackfillValueTypeInvalid, "backfill.safe.selected"},
		// 目标问题选择器
		{"选择器为空", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = "" }, risk.CodeBackfillTargetInvalid, "backfill.target.id"},
		{"选择器为空白", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = "   " }, risk.CodeBackfillTargetInvalid, "backfill.target.id"},
		{"选择器首尾带空白", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = " q1" }, risk.CodeBackfillTargetInvalid, "backfill.target.id"},
		{"选择器含控制字符", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = "q\n1" }, risk.CodeBackfillTargetInvalid, "backfill.target.id"},
		{"选择器过长", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = strings.Repeat("q", 257) }, risk.CodeBackfillTargetInvalid, "backfill.target.id"},
		{"选择器指向注入题", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = domain.InjectedID("fraud_risk") }, risk.CodeBackfillTargetInjected, "backfill.target.id"},
		{"目标题类型非法", validBinary, func(c *risk.Category) { c.Backfill.Target.Kind = "unknown" }, risk.CodeBackfillTargetKindInvalid, "backfill.target.kind"},
		{"跨类型目标为binary但高风险值错填selected", validCategorical, func(c *risk.Category) {
			c.Backfill.Target.Kind = domain.KindBinary
			c.Backfill.HighRisk = risk.Value{Selected: "scam"}
			c.Backfill.Safe = risk.Value{Probability: fp(0)}
		}, risk.CodeBackfillValueMismatch, "backfill.high_risk.selected"},
		{"跨类型目标为ordinal但安全值越界", validBinary, func(c *risk.Category) {
			c.Backfill.Target.Kind = domain.KindOrdinal
			c.Backfill.HighRisk = risk.Value{Level: ip(2)}
			c.Backfill.Safe = risk.Value{Level: ip(10)}
		}, risk.CodeBackfillValueOutOfRange, "backfill.safe.level"},
		{"跨类型目标为categorical但高风险值类型非法", validBinary, func(c *risk.Category) {
			c.Backfill.Target.Kind = domain.KindCategorical
			c.Backfill.HighRisk = risk.Value{Selected: 123}
			c.Backfill.Safe = risk.Value{Selected: "allow"}
		}, risk.CodeBackfillValueTypeInvalid, "backfill.high_risk.selected"},
	}
}

func TestValidateCategory_合法基线无问题(t *testing.T) {
	for name, c := range map[string]risk.Category{
		"binary":      validBinary(),
		"categorical": validCategorical(),
		"ordinal":     validOrdinal(),
	} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, risk.ValidateCategory(c))
		})
	}
}

func TestValidateCategory_边界合法(t *testing.T) {
	tests := []struct {
		name   string
		base   func() risk.Category
		mutate func(c *risk.Category)
	}{
		{"code 最短 2 字符", validBinary, func(c *risk.Category) { c.Code = "ab" }},
		{"code 最长 63 字符", validBinary, func(c *risk.Category) { c.Code = "a" + strings.Repeat("b_1", 20) + "xx" }},
		{"ordinal 2 级", validOrdinal, func(c *risk.Category) {
			c.Question.Levels = levels(2)
			c.Overrides = nil
			c.Backfill.Trigger.MinLevel = ip(1)
			c.Backfill.HighRisk.Level = ip(1)
		}},
		{"ordinal 10 级", validOrdinal, func(c *risk.Category) {
			c.Question.Levels = levels(10)
			c.Overrides = nil
			c.Backfill.HighRisk.Level = ip(9)
		}},
		{"categorical 255 个选项", validCategorical, func(c *risk.Category) {
			c.Question.Options = options(255)
			c.Backfill.Trigger.Values = []any{"opt_a"}
			c.Backfill.HighRisk.Selected = "opt_a"
			c.Backfill.Safe.Selected = "opt_b"
		}},
		{"binary 阈值 0 与 1", validBinary, func(c *risk.Category) {
			c.Backfill.Trigger.MinProbability = fp(0)
			c.Backfill.HighRisk.Probability = fp(1)
			c.Backfill.Safe.Probability = fp(0)
		}},
		{"选择器 256 字符", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = strings.Repeat("q", 256) }},
		{"选择器含内部空格", validBinary, func(c *risk.Category) { c.Backfill.Target.ID = "risk q 1" }},
		{"categorical 覆盖可调整选项顺序与描述", validCategorical, func(c *risk.Category) {
			c.Overrides = map[domain.Protocol]risk.Override{domain.ProtocolSystemOne: {
				Instructions: "换一种问法",
				Options:      []risk.Option{{Value: true, Description: "t"}, {Value: "scam"}, {Value: "safe"}},
			}}
		}},
		{"仅覆盖指令", validBinary, func(c *risk.Category) {
			c.Overrides = map[domain.Protocol]risk.Override{domain.ProtocolDecisions: {Instructions: "Decisions 版指令"}}
		}},
		{"禁用的分类同样要合法", validBinary, func(c *risk.Category) { c.Enabled = false }},
		{"仅审计观测：参与注入但无回填映射合法", validBinary, func(c *risk.Category) {
			c.Inject = true
			c.Backfill = nil
		}},
		{"仅规则归类：不参与注入时允许无判定标准与无回填", validBinary, func(c *risk.Category) {
			c.Inject = false
			c.Criteria = ""
			c.Backfill = nil
		}},
		{"仅规则归类：categorical 不参与注入且无回填时允许选项为空", validCategorical, func(c *risk.Category) {
			c.Inject = false
			c.Criteria = ""
			c.Question.Options = nil
			c.Backfill = nil
		}},
		{"仅规则归类：ordinal 不参与注入且无回填时允许等级为空", validOrdinal, func(c *risk.Category) {
			c.Inject = false
			c.Criteria = ""
			c.Question.Levels = nil
			c.Overrides = nil
			c.Backfill = nil
		}},
		{"同类型 categorical 允许回填调用方自有选项名（与源分类选项解耦）", validCategorical, func(c *risk.Category) {
			c.Backfill.HighRisk = risk.Value{Selected: "caller_block"}
			c.Backfill.Safe = risk.Value{Selected: "caller_pass"}
		}},
		{"同类型 ordinal 允许回填大于源等级数但不超全局上限的等级", validOrdinal, func(c *risk.Category) {
			c.Backfill.HighRisk = risk.Value{Level: ip(7)}
			c.Backfill.Safe = risk.Value{Level: ip(0)}
		}},
		{"跨类型 categorical -> binary", validCategorical, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "is_risky", Kind: domain.KindBinary}
			c.Backfill.HighRisk = risk.Value{Probability: fp(1)}
			c.Backfill.Safe = risk.Value{Probability: fp(0)}
		}},
		{"跨类型 binary -> categorical（支持布尔与字符串）", validBinary, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "action_choice", Kind: domain.KindCategorical}
			c.Backfill.HighRisk = risk.Value{Selected: true}
			c.Backfill.Safe = risk.Value{Selected: "allow"}
		}},
		{"跨类型 binary -> ordinal", validBinary, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "risk_score", Kind: domain.KindOrdinal}
			c.Backfill.HighRisk = risk.Value{Level: ip(4)}
			c.Backfill.Safe = risk.Value{Level: ip(0)}
		}},
		{"跨类型 ordinal -> binary", validOrdinal, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "is_risky", Kind: domain.KindBinary}
			c.Backfill.HighRisk = risk.Value{Probability: fp(1)}
			c.Backfill.Safe = risk.Value{Probability: fp(0)}
		}},
		{"跨类型 ordinal -> categorical", validOrdinal, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "action_choice", Kind: domain.KindCategorical}
			c.Backfill.HighRisk = risk.Value{Selected: "review"}
			c.Backfill.Safe = risk.Value{Selected: "allow"}
		}},
		{"跨类型 categorical -> ordinal", validCategorical, func(c *risk.Category) {
			c.Backfill.Target = risk.Selector{ID: "risk_score", Kind: domain.KindOrdinal}
			c.Backfill.HighRisk = risk.Value{Level: ip(3)}
			c.Backfill.Safe = risk.Value{Level: ip(0)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.base()
			tt.mutate(&c)
			assert.Empty(t, risk.ValidateCategory(c))
		})
	}
}

func TestValidateCategory_错误码矩阵(t *testing.T) {
	for _, tt := range categoryCases() {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.base()
			tt.mutate(&c)
			issues := risk.ValidateCategory(c)
			require.NotEmpty(t, issues)
			var found bool
			for _, is := range issues {
				assert.NotEmpty(t, is.Message, "每个问题都带中文消息")
				assert.True(t, hasCJK(is.Message), "消息应为中文：%q", is.Message)
				if is.Code == tt.code && is.Path == tt.path {
					found = true
				}
			}
			assert.True(t, found, "期望问题 %s @ %s，实际：%+v", tt.code, tt.path, issues)
		})
	}
}

func TestValidateCategory_一次返回全部问题(t *testing.T) {
	c := validOrdinal()
	c.Code = "Bad"
	c.Name = ""
	c.Degrade = "x"
	c.Criteria = ""
	issues := risk.ValidateCategory(c)
	codes := map[risk.Code]bool{}
	for _, is := range issues {
		codes[is.Code] = true
	}
	assert.True(t, codes[risk.CodeCategoryCodeInvalid])
	assert.True(t, codes[risk.CodeCategoryNameEmpty])
	assert.True(t, codes[risk.CodeCategoryDegradeInvalid])
	assert.True(t, codes[risk.CodeCategoryCriteriaEmpty])
	assert.Len(t, issues, 4)
}

func TestValidateCategory_不改动入参(t *testing.T) {
	c := validCategorical()
	c.Question.Options[1].Value = "safe" // 制造重复键
	before := validCategorical()
	before.Question.Options[1].Value = "safe"
	_ = risk.ValidateCategory(c)
	assert.Equal(t, before, c)
}

func TestCategorySpec(t *testing.T) {
	t.Run("binary 使用判定标准作为指令", func(t *testing.T) {
		spec := validBinary().Spec(domain.ProtocolSystemOne)
		assert.Equal(t, domain.QuestionSpec{Code: "fraud_risk", Kind: domain.KindBinary, Instructions: "判断内容是否涉及欺诈"}, spec)
	})
	t.Run("categorical 保留选项顺序与原始类型", func(t *testing.T) {
		spec := validCategorical().Spec(domain.ProtocolDecisions)
		assert.Equal(t, []domain.OptionSpec{
			{Value: "safe", Description: "安全"},
			{Value: "scam", Description: "诈骗"},
			{Value: true, Description: "布尔选项"},
		}, spec.Options)
		assert.Equal(t, "判断内容所属主题", spec.Instructions)
	})
	t.Run("ordinal 应用该协议的覆盖，其他协议用中立定义", func(t *testing.T) {
		c := validOrdinal()
		dec := c.Spec(domain.ProtocolDecisions)
		assert.Equal(t, []domain.LevelSpec{{Label: "none"}, {Label: "low"}, {Label: "medium"}, {Label: "high"}}, dec.Levels)
		s1 := c.Spec(domain.ProtocolSystemOne)
		assert.Equal(t, []domain.LevelSpec{{Label: "无"}, {Label: "轻微"}, {Label: "中等", Description: "需关注"}, {Label: "严重"}}, s1.Levels)
		assert.Equal(t, domain.KindOrdinal, s1.Kind)
	})
	t.Run("覆盖指令", func(t *testing.T) {
		c := validBinary()
		c.Overrides = map[domain.Protocol]risk.Override{domain.ProtocolDecisions: {Instructions: "Decisions 版指令"}}
		assert.Equal(t, "Decisions 版指令", c.Spec(domain.ProtocolDecisions).Instructions)
		assert.Equal(t, "判断内容是否涉及欺诈", c.Spec(domain.ProtocolSystemOne).Instructions)
	})
}

func TestCategory_EffectiveBackfillTargetKind(t *testing.T) {
	c := validBinary()
	assert.Equal(t, domain.KindBinary, c.EffectiveBackfillTargetKind())

	c.Backfill.Target.Kind = domain.KindCategorical
	assert.Equal(t, domain.KindCategorical, c.EffectiveBackfillTargetKind())

	c.Backfill = nil
	assert.Equal(t, domain.KindBinary, c.EffectiveBackfillTargetKind())
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
