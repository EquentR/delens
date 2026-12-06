package adminapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

type fakeAuditStore struct {
	events  []store.AuditEvent
	hasMore bool
	queried store.AuditQuery
}

func (f *fakeAuditStore) Query(_ context.Context, q store.AuditQuery) ([]store.AuditEvent, bool, error) {
	f.queried = q
	return f.events, f.hasMore, nil
}
func (f *fakeAuditStore) StatsSince(context.Context, time.Time) (map[string]int, int, error) {
	return map[string]int{"HIT_UPSTREAM": 3, "MISS_BYPASS": 5}, 8, nil
}

func newAuditAPI(audit *fakeAuditStore, ups *fakeUpstreamStore, pool adminapi.UpstreamPoolStatus) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{
		Auth: fakeAuthz{}, Keys: &fakeKeys{}, Upstream: ups, UpstreamPool: pool,
		Rules: &fakeRuleStore{}, Categories: &fakeCategoryStore{}, Profiles: &fakeProfileStore{},
		Config: fakeConfigStore{}, Audit: audit, Status: fakeStatusProvider{},
	})
	api.Mount(r)
	return r
}

func TestAuditEvents返回分页与过滤(t *testing.T) {
	as := &fakeAuditStore{events: []store.AuditEvent{{ID: 1, TraceID: "t1", RouteState: "HIT_UPSTREAM"}}, hasMore: true}
	r := newAuditAPI(as, &fakeUpstreamStore{}, nil)
	rec := do(r, http.MethodGet, "/api/audit-events?trace_id=t1&protocol=systemone&limit=10&offset=5", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "t1", as.queried.TraceID)
	assert.Equal(t, "systemone", as.queried.Protocol)
	assert.Equal(t, 10, as.queried.Limit)
	assert.Equal(t, 5, as.queried.Offset)
	assert.Contains(t, rec.Body.String(), `"has_more":true`)
	// 不含任何原始请求/响应字段（表中本不存在，序列化视图也不含）。
	assert.NotContains(t, rec.Body.String(), "raw")
	assert.NotContains(t, rec.Body.String(), "payload")
}

func TestAuditEvents非法过滤返回400(t *testing.T) {
	as := &fakeAuditStore{}
	r := newAuditAPI(as, &fakeUpstreamStore{}, nil)
	// limit 非数字由 HTTP 层拒绝。
	rec := do(r, http.MethodGet, "/api/audit-events?limit=abc", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(r, http.MethodGet, "/api/audit-events?min_probability=1.5", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(r, http.MethodGet, "/api/audit-events?min_probability=NaN", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(r, http.MethodGet, "/api/audit-events?since=not-a-time", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(r, http.MethodGet, "/api/audit-events?api_key_id=0", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(r, http.MethodGet, "/api/audit-events?api_key_id=abc", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAuditEvents新增分类概率时间规则模糊与APIKey过滤(t *testing.T) {
	as := &fakeAuditStore{}
	r := newAuditAPI(as, &fakeUpstreamStore{}, nil)
	rec := do(r, http.MethodGet, "/api/audit-events?api_key_id=12&category_code=fraud_risk&triggered_only=true&min_probability=0.8&rule_query=转账&since=2026-12-01T00:00:00Z&until=2026-12-01T12:00:00Z", "")

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, as.queried.APIKeyID)
	assert.Equal(t, int64(12), *as.queried.APIKeyID)
	assert.Equal(t, "fraud_risk", as.queried.CategoryCode)
	assert.True(t, as.queried.TriggeredOnly)
	require.NotNil(t, as.queried.MinProbability)
	assert.InDelta(t, 0.8, *as.queried.MinProbability, 1e-9)
	assert.Equal(t, "转账", as.queried.RuleQuery)
	require.NotNil(t, as.queried.Since)
	require.NotNil(t, as.queried.Until)
}

func TestOverview汇总快照上游与审计统计(t *testing.T) {
	ups := &fakeUpstreamStore{
		effective: []store.EffectiveUpstreamAccount{
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 1, Protocol: "systemone", Name: "primary", BaseURL: "https://up.example.com/v1",
					Enabled: true, HasCredential: true, Weight: 1,
				},
				Credential: "secret",
			},
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 2, Protocol: "systemone", Name: "backup", BaseURL: "https://bak.example.com/v1",
					Enabled: false, HasCredential: true, Weight: 1,
				},
				Credential: "secret-2",
			},
		},
	}
	pool := fakePoolStatus{
		statuses: []upstream.AccountStatus{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "primary", State: upstream.BreakerHalfOpen},
		},
	}
	r := newAuditAPI(&fakeAuditStore{}, ups, pool)
	rec := do(r, http.MethodGet, "/api/overview", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"snapshot"`)
	assert.Contains(t, rec.Body.String(), `"upstreams"`)
	assert.Contains(t, rec.Body.String(), `"total":8`)
	assert.Contains(t, rec.Body.String(), `"window_hours":24`)
	// 上游凭证不回显。
	assert.NotContains(t, rec.Body.String(), "secret")

	var parsed struct {
		Upstreams []struct {
			Protocol         string `json:"protocol"`
			Configured       bool   `json:"configured"`
			HasCredential    bool   `json:"has_credential"`
			TotalAccounts    int    `json:"total_accounts"`
			EnabledAccounts  int    `json:"enabled_accounts"`
			UsableAccounts   int    `json:"usable_accounts"`
			OpenBreakers     int    `json:"open_breakers"`
			HalfOpenBreakers int    `json:"half_open_breakers"`
		} `json:"upstreams"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &parsed))
	require.Len(t, parsed.Upstreams, 2)
	assert.Equal(t, "systemone", parsed.Upstreams[0].Protocol)
	assert.True(t, parsed.Upstreams[0].Configured)
	assert.True(t, parsed.Upstreams[0].HasCredential)
	assert.Equal(t, 2, parsed.Upstreams[0].TotalAccounts)
	assert.Equal(t, 1, parsed.Upstreams[0].EnabledAccounts)
	assert.Equal(t, 1, parsed.Upstreams[0].UsableAccounts)
	assert.Equal(t, 0, parsed.Upstreams[0].OpenBreakers)
	assert.Equal(t, 1, parsed.Upstreams[0].HalfOpenBreakers)
	assert.Equal(t, "decisions", parsed.Upstreams[1].Protocol)
	assert.False(t, parsed.Upstreams[1].Configured)
}
