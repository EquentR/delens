package store

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Column 是表结构检查使用的列描述，DataType 取自 information_schema.columns.data_type。
type Column struct {
	Name     string
	DataType string
}

// forbiddenAuditName 匹配暗示"保存原文或完整上游响应"的列名。
var forbiddenAuditName = regexp.MustCompile(`(?i)(raw|payload|body|text|content|prompt|message|request|response|input|output)`)

// allowedAuditFreeformColumns 是 audit_events 中允许使用文本/JSON/字节/数组类型的列。
// 新增此类列必须显式登记于此，从而在评审中确认其不会承载原文（G4）。
var allowedAuditFreeformColumns = map[string]struct{}{
	"trace_id":              {},
	"protocol":              {},
	"route_state":           {},
	"route_reason":          {},
	"matched_rule_ids":      {},
	"matched_rule_patterns": {},
	"category_codes":        {},
	"question_results":      {},
	"upstream_model":        {},
	"api_key_name":          {},
	"retention_tier":        {},
}

func isFreeformType(dataType string) bool {
	switch strings.ToLower(dataType) {
	case "text", "character varying", "character", "json", "jsonb", "bytea", "array":
		return true
	}
	return false
}

// LintAuditColumns 检查 audit_events 的列定义，返回全部违规说明；空表示通过。
func LintAuditColumns(cols []Column) []string {
	var violations []string
	for _, c := range cols {
		if forbiddenAuditName.MatchString(c.Name) {
			violations = append(violations, fmt.Sprintf("列 %q 的名称暗示保存原文或完整上游响应", c.Name))
			continue
		}
		if isFreeformType(c.DataType) {
			if _, ok := allowedAuditFreeformColumns[c.Name]; !ok {
				violations = append(violations, fmt.Sprintf("列 %q（%s）属于自由文本类类型且未登记在允许清单中", c.Name, c.DataType))
			}
		}
	}
	return violations
}

// ListColumns 读取当前 schema 中某张表的列定义。
func ListColumns(ctx context.Context, s *Store, table string) ([]Column, error) {
	var cols []Column
	err := s.DB.WithContext(ctx).Raw(`
		SELECT column_name AS name, data_type
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ?
		ORDER BY ordinal_position`, table).Scan(&cols).Error
	if err != nil {
		return nil, fmt.Errorf("读取表 %s 的列定义失败：%w", table, err)
	}
	return cols, nil
}
