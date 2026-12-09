package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EquentR/delens/internal/domain"
)

// AuditEvent 是一条审计事件的查询视图。字段与 audit_events 表对应，
// 绝不包含原始请求文本或完整上游响应（G4：表中本就没有这些列）。
type AuditEvent struct {
	ID                  int64            `json:"id"`
	CreatedAt           time.Time        `json:"created_at"`
	TraceID             string           `json:"trace_id"`
	Protocol            string           `json:"protocol"`
	RouteState          string           `json:"route_state"`
	RouteReason         string           `json:"route_reason"`
	MatchedRuleIDs      []string         `json:"matched_rule_ids"`
	MatchedRulePatterns []string         `json:"matched_rule_patterns"`
	CategoryCodes       []string         `json:"category_codes"`
	QuestionResults     []map[string]any `json:"question_results"`
	UpstreamModel       string           `json:"upstream_model"`
	LatencyMS           int              `json:"latency_ms"`
	Fallback            bool             `json:"fallback"`
	APIKeyID            *int64           `json:"api_key_id"`
	APIKeyName          string           `json:"api_key_name"`
	// 调用方原题的答案来源计数（ADR-0011）：发往上游、被分类接管合成、按问题档案合成。
	CallerQuestionsForwarded   int    `json:"caller_questions_forwarded"`
	CallerQuestionsReplaced    int    `json:"caller_questions_replaced"`
	CallerQuestionsSynthesized int    `json:"caller_questions_synthesized"`
	RetentionTier              string `json:"retention_tier"`
}

// AuditQuery 是审计查询的过滤条件。零值表示不过滤。
type AuditQuery struct {
	TraceID        string
	Protocol       string
	RouteState     string
	APIKeyID       *int64
	CategoryCode   string
	TriggeredOnly  bool
	MinProbability *float64
	Since          *time.Time
	Until          *time.Time
	RuleQuery      string
	// Limit 是分页大小（1–200，默认 50）；Offset 是偏移。
	Limit  int
	Offset int
}

// AuditStore 提供审计事件的只读查询。
type AuditStore struct {
	s *Store
}

// NewAuditStore 返回审计查询仓库。
func NewAuditStore(s *Store) *AuditStore {
	return &AuditStore{s: s}
}

type auditRow struct {
	ID                  int64     `gorm:"column:id"`
	CreatedAt           time.Time `gorm:"column:created_at"`
	TraceID             string    `gorm:"column:trace_id"`
	Protocol            string    `gorm:"column:protocol"`
	RouteState          string    `gorm:"column:route_state"`
	RouteReason         string    `gorm:"column:route_reason"`
	MatchedRuleIDs      string    `gorm:"column:matched_rule_ids"`
	MatchedRulePatterns string    `gorm:"column:matched_rule_patterns"`
	CategoryCodes       string    `gorm:"column:category_codes"`
	QuestionResults     []byte    `gorm:"column:question_results"`
	UpstreamModel       string    `gorm:"column:upstream_model"`
	LatencyMS           int       `gorm:"column:latency_ms"`
	Fallback            bool      `gorm:"column:fallback"`
	APIKeyID            *int64    `gorm:"column:api_key_id"`
	APIKeyName          string    `gorm:"column:api_key_name"`
	// 调用方原题答案来源计数（ADR-0011）。
	CallerQuestionsForwarded   int    `gorm:"column:caller_questions_forwarded"`
	CallerQuestionsReplaced    int    `gorm:"column:caller_questions_replaced"`
	CallerQuestionsSynthesized int    `gorm:"column:caller_questions_synthesized"`
	RetentionTier              string `gorm:"column:retention_tier"`
}

// pgArrayToSlice 把 PostgreSQL text[] 输出（{a,b}）解析为字符串切片。
// 驱动的扫描行为依赖类型；这里以字符串读取再解析，避开驱动差异。
func pgArrayToSlice(s string) []string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '{' {
		return []string{}
	}
	s = s[1 : len(s)-1]
	if s == "" {
		return []string{}
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\\' && i+1 < len(s):
			cur.WriteByte(s[i+1])
			i++
		case ch == '"':
			inQuote = !inQuote
		case ch == ',' && !inQuote:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	out = append(out, cur.String())
	return out
}

func (r auditRow) view() AuditEvent {
	qr := []map[string]any{}
	if len(r.QuestionResults) > 0 {
		_ = json.Unmarshal(r.QuestionResults, &qr)
	}
	return AuditEvent{
		ID: r.ID, CreatedAt: r.CreatedAt, TraceID: r.TraceID, Protocol: r.Protocol,
		RouteState: r.RouteState, RouteReason: r.RouteReason,
		MatchedRuleIDs: pgArrayToSlice(r.MatchedRuleIDs), MatchedRulePatterns: pgArrayToSlice(r.MatchedRulePatterns),
		CategoryCodes:   pgArrayToSlice(r.CategoryCodes),
		QuestionResults: qr, UpstreamModel: r.UpstreamModel, LatencyMS: r.LatencyMS,
		Fallback: r.Fallback, APIKeyID: r.APIKeyID, APIKeyName: r.APIKeyName,
		CallerQuestionsForwarded: r.CallerQuestionsForwarded, CallerQuestionsReplaced: r.CallerQuestionsReplaced,
		CallerQuestionsSynthesized: r.CallerQuestionsSynthesized, RetentionTier: r.RetentionTier,
	}
}

var validAuditProtocols = map[string]bool{
	string(domain.ProtocolSystemOne): true,
	string(domain.ProtocolDecisions): true,
}

var validRouteStates = map[string]bool{
	"HIT_UPSTREAM": true, "MISS_SAMPLED_UPSTREAM": true, "MISS_BYPASS": true,
	"MISS_FORWARD": true, "UPSTREAM_FALLBACK": true,
}

// ErrInvalidAuditQuery 表示查询过滤条件不合法。用 errors.Is 判断。
var ErrInvalidAuditQuery = errInvalid("审计查询过滤条件无效")

// errInvalid 表示审计查询过滤条件不合法。
type errInvalid string

func (e errInvalid) Error() string { return string(e) }

// StatsSince 统计 since 之后的审计事件：按路由状态分组的计数与总数。
// 用于运行总览，窗口由调用方指定（例如近 24 小时）。
func (a *AuditStore) StatsSince(ctx context.Context, since time.Time) (map[string]int, int, error) {
	rows := []struct {
		RouteState string `gorm:"column:route_state"`
		N          int    `gorm:"column:n"`
	}{}
	err := a.s.DB.WithContext(ctx).Raw(
		`SELECT route_state, count(*) AS n FROM audit_events WHERE created_at >= ? GROUP BY route_state`, since,
	).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("统计审计事件失败：%w", err)
	}
	byState := make(map[string]int, len(rows))
	total := 0
	for _, r := range rows {
		byState[r.RouteState] = r.N
		total += r.N
	}
	return byState, total, nil
}

// Query 按过滤条件分页查询审计事件，按 created_at、id 降序（最新在前），顺序稳定。
// 返回当前页事件与是否还有下一页。过滤条件非法返回错误。
func (a *AuditStore) Query(ctx context.Context, q AuditQuery) ([]AuditEvent, bool, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where := []string{"true"}
	args := []any{}
	if q.TraceID != "" {
		where = append(where, "trace_id = ?")
		args = append(args, q.TraceID)
	}
	if q.Protocol != "" {
		if !validAuditProtocols[q.Protocol] {
			return nil, false, fmt.Errorf("%w：协议过滤条件无效", ErrInvalidAuditQuery)
		}
		where = append(where, "protocol = ?")
		args = append(args, q.Protocol)
	}
	if q.RouteState != "" {
		if !validRouteStates[q.RouteState] {
			return nil, false, fmt.Errorf("%w：路由状态过滤条件无效", ErrInvalidAuditQuery)
		}
		where = append(where, "route_state = ?")
		args = append(args, q.RouteState)
	}
	if q.APIKeyID != nil {
		if *q.APIKeyID <= 0 {
			return nil, false, fmt.Errorf("%w：api_key_id 必须为正整数", ErrInvalidAuditQuery)
		}
		where = append(where, "api_key_id = ?")
		args = append(args, *q.APIKeyID)
	}
	if q.CategoryCode != "" {
		where = append(where, `(? = ANY(category_codes) OR EXISTS (SELECT 1 FROM jsonb_array_elements(question_results) qr WHERE qr->>'code' = ?))`)
		args = append(args, q.CategoryCode, q.CategoryCode)
	}
	if q.TriggeredOnly {
		where = append(where, `EXISTS (SELECT 1 FROM jsonb_array_elements(question_results) qr WHERE (qr->>'triggered')::boolean = true)`)
	}
	if q.MinProbability != nil {
		p := *q.MinProbability
		if math.IsNaN(p) || p < 0 || p > 1 {
			return nil, false, fmt.Errorf("%w：概率阈值必须在 [0, 1] 范围内", ErrInvalidAuditQuery)
		}
		where = append(where, `EXISTS (
			SELECT 1 FROM jsonb_array_elements(question_results) qr
			WHERE (? = '' OR qr->>'code' = ?)
			  AND (
			    (jsonb_typeof(qr->'probability') = 'number' AND (qr->>'probability')::double precision >= ?)
			    OR (jsonb_typeof(qr->'probabilities') = 'array' AND EXISTS (
			      SELECT 1 FROM jsonb_array_elements_text(qr->'probabilities') pv WHERE pv::double precision >= ?
			    ))
			  )
		)`)
		args = append(args, q.CategoryCode, q.CategoryCode, p, p)
	}
	if q.Since != nil && q.Until != nil && q.Since.After(*q.Until) {
		return nil, false, fmt.Errorf("%w：开始时间不能晚于结束时间", ErrInvalidAuditQuery)
	}
	if q.Since != nil {
		where = append(where, "created_at >= ?")
		args = append(args, *q.Since)
	}
	if q.Until != nil {
		where = append(where, "created_at <= ?")
		args = append(args, *q.Until)
	}
	if rq := strings.TrimSpace(q.RuleQuery); rq != "" {
		like := "%" + escapeLike(rq) + "%"
		where = append(where, `(EXISTS (SELECT 1 FROM unnest(matched_rule_patterns) p WHERE p ILIKE ? ESCAPE '\') OR EXISTS (SELECT 1 FROM unnest(matched_rule_ids) r WHERE r ILIKE ? ESCAPE '\'))`)
		args = append(args, like, like)
	}

	sql := `SELECT id, created_at, trace_id, protocol, route_state, route_reason,
		matched_rule_ids::text, matched_rule_patterns::text, category_codes::text, question_results,
		upstream_model, latency_ms, fallback, api_key_id, api_key_name,
		caller_questions_forwarded, caller_questions_replaced, caller_questions_synthesized, retention_tier
		FROM audit_events WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	// 多取一条用于判断是否还有下一页。
	args = append(args, limit+1, q.Offset)

	rows := []auditRow{}
	if err := a.s.DB.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("查询审计事件失败：%w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]AuditEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.view())
	}
	return out, hasMore, nil
}
