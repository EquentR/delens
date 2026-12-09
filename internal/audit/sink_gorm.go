package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/store"
)

// gormSink 把事件批量写入 audit_events 表。
type gormSink struct {
	db *gorm.DB
}

// NewGormSink 返回写入 audit_events 的 Sink。db 通常为 store.Store.DB。
//
// 使用显式列的批量 INSERT：数组与 JSONB 列以文本字面量加类型转换传入，
// 避免 GORM 把切片参数展开为逗号列表。id 由数据库生成。
func NewGormSink(db *gorm.DB) Sink {
	return &gormSink{db: db}
}

const insertPrefix = `INSERT INTO audit_events
(created_at, trace_id, protocol, route_state, route_reason, matched_rule_ids, matched_rule_patterns, category_codes,
 question_results, upstream_model, latency_ms, fallback, api_key_id, api_key_name,
 caller_questions_forwarded, caller_questions_replaced, caller_questions_synthesized, retention_tier) VALUES `

const insertRow = `(?, ?, ?, ?, ?, ?::text[], ?::text[], ?::text[], ?::jsonb, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// WriteBatch 实现 Sink；整批在一条语句内原子写入。
func (g *gormSink) WriteBatch(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	rows := make([]string, 0, len(events))
	args := make([]any, 0, len(events)*18)
	for _, e := range events {
		qr := e.QuestionResults
		if qr == nil {
			qr = []QuestionResult{}
		}
		qrJSON, err := json.Marshal(qr)
		if err != nil {
			return fmt.Errorf("序列化问题结果摘要失败：%w", err)
		}
		rows = append(rows, insertRow)
		args = append(args,
			e.CreatedAt, e.TraceID, string(e.Protocol), string(e.RouteState), string(e.RouteReason),
			store.EncodePGTextArray(e.MatchedRuleIDs), store.EncodePGTextArray(e.MatchedRulePatterns), store.EncodePGTextArray(e.CategoryCodes),
			string(qrJSON), e.UpstreamModel, e.LatencyMS, e.Fallback, e.APIKeyID, e.APIKeyName,
			e.CallerQuestionsForwarded, e.CallerQuestionsReplaced, e.CallerQuestionsSynthesized, string(e.RetentionTier),
		)
	}
	if err := g.db.WithContext(ctx).Exec(insertPrefix+strings.Join(rows, ","), args...).Error; err != nil {
		return fmt.Errorf("批量写入审计事件失败（%d 条）：%w", len(events), err)
	}
	return nil
}
