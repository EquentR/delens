package store_test

import (
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/store"
)

func fp(f float64) *float64 { return &f }
func ip(i int) *int         { return &i }

// 以下是三种标准类型的合法分类基线，供单元与集成测试共用。

func sampleBinary() risk.Category {
	return risk.Category{
		Code: "fraud_risk", Name: "欺诈风险", Criteria: "判断内容是否涉及欺诈", Enabled: true, Priority: 10,
		Degrade: risk.DegradeClose, Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: fp(0.8)},
			Target:   risk.Selector{ID: "caller_q1"},
			HighRisk: risk.Value{Probability: fp(1)},
			Safe:     risk.Value{Probability: fp(0)},
		},
	}
}

func sampleCategorical() risk.Category {
	return risk.Category{
		Code: "topic_class", Name: "主题分类", Criteria: "判断内容所属主题", Enabled: true, Priority: 5,
		Degrade: risk.DegradeOpen, Kind: domain.KindCategorical,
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

func sampleOrdinal() risk.Category {
	return risk.Category{
		Code: "severity", Name: "严重程度", Criteria: "评估内容的严重程度", Enabled: false, Priority: 1,
		Degrade: risk.DegradeOpen, Kind: domain.KindOrdinal,
		Question: risk.QuestionDef{Levels: []risk.Level{
			{Label: "无"}, {Label: "轻微"}, {Label: "中等", Description: "需关注"}, {Label: "严重"},
		}},
		Overrides: map[domain.Protocol]risk.Override{
			domain.ProtocolDecisions: {Instructions: "Rate the severity.", Levels: []risk.Level{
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

func sampleProfile() risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolSystemOne, QuestionID: "caller_q1", SourceType: "noul", Kind: domain.KindBinary,
		Safe: risk.Value{Probability: fp(0.02)},
	}
}

func sampleProfileOrdinal() risk.Profile {
	return risk.Profile{
		Protocol: domain.ProtocolDecisions, QuestionID: "caller_q3", Kind: domain.KindOrdinal,
		Safe: risk.Value{Level: ip(0)},
	}
}

func sampleRules() []rules.Definition {
	return []rules.Definition{
		{ID: "allow-1", Kind: rules.KindAllow, Pattern: "安全词", Enabled: true},
		{ID: "kw-1", Kind: rules.KindKeyword, Pattern: "攻击", Enabled: true, CategoryCode: "fraud_risk", Priority: 5},
	}
}

func sampleConfig() store.ConfigSet {
	return store.ConfigSet{
		Rules:      sampleRules(),
		Categories: []risk.Category{sampleBinary(), sampleCategorical(), sampleOrdinal()},
		Profiles:   []risk.Profile{sampleProfile(), sampleProfileOrdinal()},
	}
}
