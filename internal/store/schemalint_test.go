package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/store"
)

func TestLintAuditColumns_合规的列通过(t *testing.T) {
	cols := []store.Column{
		{Name: "id", DataType: "bigint"},
		{Name: "created_at", DataType: "timestamp with time zone"},
		{Name: "trace_id", DataType: "text"},
		{Name: "protocol", DataType: "text"},
		{Name: "route_state", DataType: "text"},
		{Name: "route_reason", DataType: "text"},
		{Name: "matched_rule_ids", DataType: "ARRAY"},
		{Name: "matched_rule_patterns", DataType: "ARRAY"},
		{Name: "category_codes", DataType: "ARRAY"},
		{Name: "question_results", DataType: "jsonb"},
		{Name: "upstream_model", DataType: "text"},
		{Name: "latency_ms", DataType: "integer"},
		{Name: "fallback", DataType: "boolean"},
		{Name: "api_key_id", DataType: "bigint"},
		{Name: "api_key_name", DataType: "text"},
		{Name: "retention_tier", DataType: "text"},
	}
	assert.Empty(t, store.LintAuditColumns(cols))
}

func TestLintAuditColumns_黑名单列名被拒绝(t *testing.T) {
	for _, name := range []string{"raw_text", "payload", "request_body", "response_text", "upstream_response", "prompt", "content", "message", "RAW_INPUT"} {
		v := store.LintAuditColumns([]store.Column{{Name: name, DataType: "integer"}})
		if assert.NotEmpty(t, v, name) {
			assert.Contains(t, v[0], name)
		}
	}
}

func TestLintAuditColumns_不在允许清单的文本类列被拒绝(t *testing.T) {
	for _, dt := range []string{"text", "character varying", "jsonb", "json", "bytea", "ARRAY"} {
		v := store.LintAuditColumns([]store.Column{{Name: "extra_info", DataType: dt}})
		assert.NotEmpty(t, v, dt)
	}
}

func TestLintAuditColumns_非文本类的未知列允许(t *testing.T) {
	assert.Empty(t, store.LintAuditColumns([]store.Column{
		{Name: "attempt_count", DataType: "integer"},
		{Name: "flagged", DataType: "boolean"},
	}))
}
