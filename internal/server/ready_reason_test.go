package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/server"
)

// reasonError 声明自己的原因可以对外展示。
type reasonError struct{ reason string }

func (e reasonError) Error() string       { return "内部细节：" + sentinel }
func (e reasonError) ReadyReason() string { return e.reason }

func TestReadyz只展示声明为可公开的未就绪原因(t *testing.T) {
	h, _ := newTestServer(t,
		server.ReadyCheck{Name: "rules_snapshot", Check: func(context.Context) error {
			return reasonError{reason: "尚未加载规则快照"}
		}},
		server.ReadyCheck{Name: "database", Check: func(context.Context) error {
			return errors.New("dial tcp 10.0.0.9:5432: " + sentinel)
		}},
	)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var body struct {
		Failed  []string          `json:"failed"`
		Reasons map[string]string `json:"reasons"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{"rules_snapshot", "database"}, body.Failed)
	assert.Equal(t, map[string]string{"rules_snapshot": "尚未加载规则快照"}, body.Reasons)
	assert.NotContains(t, rec.Body.String(), sentinel, "未声明可公开的错误细节不得出现在响应中")
}
