package adminapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/store"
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

func newAuditAPI(audit *fakeAuditStore, res adminapi.UpstreamResolver) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{
		Auth: fakeAuthz{}, Keys: &fakeKeys{}, Upstream: &fakeUpstreamStore{}, Resolver: res,
		Rules: &fakeRuleStore{}, Categories: &fakeCategoryStore{}, Profiles: &fakeProfileStore{},
		Config: fakeConfigStore{}, Audit: audit, Status: fakeStatusProvider{},
	})
	api.Mount(r)
	return r
}

func TestAuditEvents返回分页与过滤(t *testing.T) {
	as := &fakeAuditStore{events: []store.AuditEvent{{ID: 1, TraceID: "t1", RouteState: "HIT_UPSTREAM"}}, hasMore: true}
	r := newAuditAPI(as, fakeResolver{})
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
	r := newAuditAPI(as, fakeResolver{})
	// limit 非数字由 HTTP 层拒绝。
	rec := do(r, http.MethodGet, "/api/audit-events?limit=abc", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestOverview汇总快照上游与审计统计(t *testing.T) {
	res := fakeResolver{eff: adminapi.EffectiveUpstream{
		Endpoint: upstreamEndpointForTest(), Source: "db", DBConfigured: true,
	}}
	r := newAuditAPI(&fakeAuditStore{}, res)
	rec := do(r, http.MethodGet, "/api/overview", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"snapshot"`)
	assert.Contains(t, rec.Body.String(), `"upstreams"`)
	assert.Contains(t, rec.Body.String(), `"total":8`)
	assert.Contains(t, rec.Body.String(), `"window_hours":24`)
	// 上游凭证不回显。
	assert.NotContains(t, rec.Body.String(), "secret")
}
