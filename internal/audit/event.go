// Package audit 实现审计事件模型、保留层级推导、有界两级队列与最小批量写入器。
//
// 设计约束（规格 §6、ADR-0001）：
//   - 事件为强类型结构，字段与 audit_events 表的列一一对应，不含任何自由文本或任意 map；
//     原始文本与完整上游响应永远不会进入本包。
//   - Emit 永不阻塞主链路：队列满载时丢弃并计数，写入失败时有限重试后丢弃并计数。
//   - 整体为"尽力而为"：可靠性、去重、分区与 TTL 清理属阶段二/待研究（信息缺口 I-05），
//     本包不对其作任何承诺。
package audit

import (
	"time"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// Tier 是保留层级，对应 audit_events.retention_tier。
type Tier string

const (
	// TierLong 是长期保留：规则命中、拦截（分类触发）、降级、被跳过的分类。
	TierLong Tier = "long"
	// TierShort 是短期保留：普通放行、盲测采样。
	TierShort Tier = "short"
)

// QuestionResult 是一个自定义问题结果的结构化摘要，不含任何原文。
// 对应 audit_events.question_results（JSONB 数组）的元素。
type QuestionResult struct {
	// Code 是自定义分类 code（来自管理员配置，非请求原文）。
	Code string `json:"code"`
	// Kind 是标准问题类型。
	Kind domain.QuestionKind `json:"kind"`
	// SourceType 是协议原生问题类型，如 noul、predicate。
	SourceType string `json:"source_type"`
	// Probability 是 binary 的概率；其他类型为 nil。
	Probability *float64 `json:"probability"`
	// Probabilities 是 categorical（按分类选项顺序）或 ordinal（按等级 0..N-1 顺序）的归一化原始概率分布；binary 为 nil。
	Probabilities []float64 `json:"probabilities,omitempty"`
	// Level 是 ordinal 选中的等级索引；其他类型为 nil。
	Level *int `json:"level"`
	// OptionIndex 是 categorical 选中项在选项列表中的下标；其他类型为 nil。
	OptionIndex *int `json:"option_index"`
	// Triggered 表示该分类被判定为触发（拦截/命中风险）。
	Triggered bool `json:"triggered"`
	// Degraded 表示该分类的结果来自降级（上游失败后的安全值/回填）。
	Degraded bool `json:"degraded"`
}

// Event 是一条审计事件。字段与 audit_events 的列一一对应（id 由数据库生成）。
//
// 不得新增自由文本或 map 类字段；新增字段须同步更新序列化白名单黄金测试、
// store.allowedAuditFreeformColumns 与规格 §6（G4）。
type Event struct {
	CreatedAt           time.Time          `json:"created_at"`
	TraceID             string             `json:"trace_id"`
	Protocol            domain.Protocol    `json:"protocol"`
	RouteState          domain.RouteState  `json:"route_state"`
	RouteReason         domain.RouteReason `json:"route_reason"`
	MatchedRuleIDs      []string           `json:"matched_rule_ids"`
	MatchedRulePatterns []string           `json:"matched_rule_patterns"`
	CategoryCodes       []string           `json:"category_codes"`
	QuestionResults     []QuestionResult   `json:"question_results"`
	UpstreamModel       string             `json:"upstream_model"`
	LatencyMS           int                `json:"latency_ms"`
	Fallback            bool               `json:"fallback"`
	APIKeyID            *int64             `json:"api_key_id"`
	APIKeyName          string             `json:"api_key_name"`
	// CallerQuestionsForwarded、CallerQuestionsReplaced、CallerQuestionsSynthesized 是调用方原题的答案来源计数
	// （ADR-0011）：发往上游、被分类接管合成、按问题档案合成。仅记数量，不含题号；未调用上游时均为 0。
	CallerQuestionsForwarded   int  `json:"caller_questions_forwarded"`
	CallerQuestionsReplaced    int  `json:"caller_questions_replaced"`
	CallerQuestionsSynthesized int  `json:"caller_questions_synthesized"`
	RetentionTier              Tier `json:"retention_tier"`
}

// DeriveTier 按事件内容推导保留层级，忽略事件上已有的 RetentionTier。
//
// 长期：规则命中；降级（路由状态为 UPSTREAM_FALLBACK、Fallback 标志或任一分类结果降级）；
// 拦截（任一分类结果触发）；被跳过的分类（INJECTION_SKIPPED，OD-05）。
// 其余（盲测采样、短路放行、普通转发）为短期。
func DeriveTier(e Event) Tier {
	if e.RouteState == domain.RouteHitUpstream ||
		e.RouteState == domain.RouteUpstreamFallback ||
		e.Fallback ||
		e.RouteReason == domain.ReasonInjectionSkipped {
		return TierLong
	}
	for _, q := range e.QuestionResults {
		if q.Triggered || q.Degraded {
			return TierLong
		}
	}
	return TierShort
}

// Normalize 返回补全后的事件副本：推导保留层级、补全零值时间，并丢弃不合法的追踪 ID。
// 追踪 ID 是事件中唯一由外部输入控制的字符串，不合法时可能夹带原文，故置空而不是写入。
func (e Event) Normalize(now time.Time) Event {
	e.RetentionTier = DeriveTier(e)
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	if !trace.Valid(e.TraceID) {
		e.TraceID = ""
	}
	return e
}
