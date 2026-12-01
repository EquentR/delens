package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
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
 question_results, upstream_model, latency_ms, fallback, retention_tier) VALUES `

const insertRow = `(?, ?, ?, ?, ?, ?::text[], ?::text[], ?::text[], ?::jsonb, ?, ?, ?, ?)`

// WriteBatch 实现 Sink；整批在一条语句内原子写入。
func (g *gormSink) WriteBatch(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	rows := make([]string, 0, len(events))
	args := make([]any, 0, len(events)*13)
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
			pgTextArray(e.MatchedRuleIDs), pgTextArray(e.MatchedRulePatterns), pgTextArray(e.CategoryCodes),
			string(qrJSON), e.UpstreamModel, e.LatencyMS, e.Fallback, string(e.RetentionTier),
		)
	}
	if err := g.db.WithContext(ctx).Exec(insertPrefix+strings.Join(rows, ","), args...).Error; err != nil {
		return fmt.Errorf("批量写入审计事件失败（%d 条）：%w", len(events), err)
	}
	return nil
}

// pgTextArray 把字符串切片编码为 PostgreSQL text[] 字面量；nil 编码为空数组。
func pgTextArray(items []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, s := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		for _, r := range s {
			if r == '\\' || r == '"' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}
