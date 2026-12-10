package adminapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/telemetry"
)

type fakeAuditSettingsStore struct {
	cfg store.AuditSettings
}

func (f *fakeAuditSettingsStore) GetInjectionMode(context.Context) (domain.InjectionMode, error) {
	return domain.InjectionModeAppend, nil
}

func (f *fakeAuditSettingsStore) SetInjectionMode(context.Context, domain.InjectionMode) (int64, error) {
	return 1, nil
}

func (f *fakeAuditSettingsStore) GetCaptureTriggeredPayload(context.Context) (bool, error) {
	return f.cfg.CaptureTriggeredPayload, nil
}

func (f *fakeAuditSettingsStore) SetCaptureTriggeredPayload(_ context.Context, enabled bool) (int64, error) {
	f.cfg.CaptureTriggeredPayload = enabled
	return 1, nil
}

func (f *fakeAuditSettingsStore) GetAuditSettings(context.Context) (store.AuditSettings, error) {
	return f.cfg, nil
}

func (f *fakeAuditSettingsStore) SetAuditSettings(_ context.Context, cfg store.AuditSettings) (int64, error) {
	if !store.ValidRetentionDays(cfg.RetentionLongDays) || !store.ValidRetentionDays(cfg.RetentionShortDays) {
		return 0, store.ErrInvalidRetentionDays
	}
	f.cfg = cfg
	return 2, nil
}

type fakeAuditGCStore struct {
	status store.AuditGCStatus
}

func (f *fakeAuditGCStore) GetStatus(context.Context) (store.AuditGCStatus, error) {
	return f.status, nil
}

type fakeAuditGCRunner struct {
	res store.AuditGCResult
	err error
}

func (f *fakeAuditGCRunner) RunNow(context.Context) (store.AuditGCResult, error) {
	return f.res, f.err
}

type fakeTelemetryStore struct {
	eff store.EffectiveTelemetrySettings
}

func (f *fakeTelemetryStore) Get(context.Context) (store.TelemetrySettings, error) {
	return f.eff.TelemetrySettings, nil
}

func (f *fakeTelemetryStore) GetEffective(context.Context) (store.EffectiveTelemetrySettings, error) {
	return f.eff, nil
}

func (f *fakeTelemetryStore) Save(_ context.Context, in store.TelemetryInput) (store.TelemetrySettings, error) {
	if err := store.ValidateTelemetryInput(in, len(f.eff.OTLPHeaders) > 0, f.eff.LangfuseSecretKey != ""); err != nil {
		return store.TelemetrySettings{}, err
	}
	f.eff.Mode = in.Mode
	f.eff.ExportScope = in.ExportScope
	f.eff.IncludePayloads = in.IncludePayloads
	if in.MaxPayloadBytes > 0 {
		f.eff.MaxPayloadBytes = in.MaxPayloadBytes
	}
	f.eff.OTLPEndpoint = in.OTLPEndpoint
	f.eff.OTLPSignal = in.OTLPSignal
	f.eff.OTLPEncoding = in.OTLPEncoding
	if in.OTLPHeaders != nil {
		next := map[string]string{}
		names := []string{}
		for k, v := range in.OTLPHeaders {
			if v == nil {
				next[k] = f.eff.OTLPHeaders[k]
			} else {
				next[k] = *v
			}
			names = append(names, k)
		}
		f.eff.OTLPHeaders = next
		f.eff.OTLPHeaderNames = names
	}
	f.eff.LangfuseBaseURL = in.LangfuseBaseURL
	f.eff.LangfusePublicKey = in.LangfusePublicKey
	if in.LangfuseSecretKey != nil {
		f.eff.LangfuseSecretKey = *in.LangfuseSecretKey
	}
	f.eff.HasLangfuseSecret = f.eff.LangfuseSecretKey != ""
	f.eff.LangfuseExportScores = in.LangfuseExportScores
	f.eff.Version++
	return f.eff.TelemetrySettings, nil
}

type fakeTelemetryStatus struct {
	stats telemetry.Stats
}

func (f *fakeTelemetryStatus) Stats() telemetry.Stats {
	return f.stats
}

func newTelemetryGCAPI(as *fakeAuditSettingsStore, gc *fakeAuditGCStore, runner *fakeAuditGCRunner, ts *fakeTelemetryStore, tst *fakeTelemetryStatus) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{
		Auth:            fakeAuthz{},
		Keys:            &fakeKeys{},
		Upstream:        &fakeUpstreamStore{},
		Settings:        as,
		AuditGC:         gc,
		AuditGCRunner:   runner,
		Telemetry:       ts,
		TelemetryStatus: tst,
	})
	api.Mount(r)
	return r
}

func TestAuditSettingsAndGC_读写校验与立即执行(t *testing.T) {
	now := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	as := &fakeAuditSettingsStore{
		cfg: store.AuditSettings{
			CaptureTriggeredPayload: false,
			RetentionLongDays:       180,
			RetentionShortDays:      3,
		},
	}
	gc := &fakeAuditGCStore{
		status: store.AuditGCStatus{
			LastRunAt:        &now,
			LastTrigger:      "scheduled",
			LastStatus:       "succeeded",
			LastDeletedShort: 12,
		},
	}
	runner := &fakeAuditGCRunner{
		res: store.AuditGCResult{
			Trigger:      "manual",
			DeletedLong:  1,
			DeletedShort: 4,
			DurationMS:   15,
		},
	}

	r := newTelemetryGCAPI(as, gc, runner, &fakeTelemetryStore{}, &fakeTelemetryStatus{})

	rec := do(r, http.MethodGet, "/api/config/audit-settings", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"retention_long_days":180`)
	assert.Contains(t, rec.Body.String(), `"retention_short_days":3`)

	// 部分更新（仅传 retention_short_days）应保留原有 capture_triggered_payload 与 retention_long_days。
	rec = do(r, http.MethodPut, "/api/config/audit-settings", `{"retention_short_days":7}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 180, as.cfg.RetentionLongDays)
	assert.Equal(t, 7, as.cfg.RetentionShortDays)

	// 非法保留天数被拒绝。
	rec = do(r, http.MethodPut, "/api/config/audit-settings", `{"retention_long_days":-1}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// 查询 GC 状态。
	rec = do(r, http.MethodGet, "/api/audit-gc/status", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"last_deleted_short":12`)

	// 手动立即执行 GC。
	rec = do(r, http.MethodPost, "/api/audit-gc/run", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"deleted_short":4`)

	// 若已在执行，返回 409。
	runner.err = store.ErrAuditGCAlreadyRunning
	rec = do(r, http.MethodPost, "/api/audit-gc/run", `{}`)
	require.Equal(t, http.StatusConflict, rec.Code)
}

func TestTelemetryAdminAPI_脱敏读写测试连接与队列指标(t *testing.T) {
	var hitTrace atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/public/otel/v1/traces" {
			hitTrace.Add(1)
			assert.Contains(t, r.Header.Get("Authorization"), "Basic ")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	ts := &fakeTelemetryStore{
		eff: store.EffectiveTelemetrySettings{
			TelemetrySettings: store.TelemetrySettings{
				Mode:            store.TelemetryModeDisabled,
				ExportScope:     store.TelemetryScopeHitOnly,
				IncludePayloads: true,
				MaxPayloadBytes: store.DefaultTelemetryMaxPayloadBytes,
				OTLPSignal:      store.OTLPSignalTraces,
				OTLPEncoding:    store.OTLPEncodingProtobuf,
				OTLPHeaderNames: []string{},
			},
			OTLPHeaders: map[string]string{},
		},
	}
	tst := &fakeTelemetryStatus{
		stats: telemetry.Stats{
			Mode:          telemetry.ModeLangfuse,
			QueueDepth:    3,
			QueueCapacity: 1024,
			ExportedTotal: 88,
		},
	}

	r := newTelemetryGCAPI(&fakeAuditSettingsStore{}, &fakeAuditGCStore{}, &fakeAuditGCRunner{}, ts, tst)

	// 保存 Langfuse 配置。
	body, _ := json.Marshal(map[string]any{
		"mode":                   "langfuse",
		"export_scope":           "all",
		"include_payloads":       true,
		"langfuse_base_url":      srv.URL,
		"langfuse_public_key":    "pk-test",
		"langfuse_secret_key":    "sk-very-secret",
		"langfuse_export_scores": false,
	})
	rec := do(r, http.MethodPut, "/api/config/telemetry", string(body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "sk-very-secret")
	assert.Contains(t, rec.Body.String(), `"has_langfuse_secret":true`)

	// GET 不泄露密钥。
	rec = do(r, http.MethodGet, "/api/config/telemetry", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "sk-very-secret")
	assert.Contains(t, rec.Body.String(), `"has_langfuse_secret":true`)

	// 测试连接（不传 secret_key 时自动沿用库中已保存密文解密后的密钥）。
	rec = do(r, http.MethodPost, "/api/config/telemetry/test", `{"mode":"langfuse","langfuse_base_url":"`+srv.URL+`","langfuse_public_key":"pk-test"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"ok":true`)
	assert.Equal(t, int32(1), hitTrace.Load())

	// 状态指标查询。
	rec = do(r, http.MethodGet, "/api/telemetry/status", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"exported_total":88`)
	assert.Contains(t, rec.Body.String(), `"queue_capacity":1024`)

	// 显式传 max_payload_bytes: 0 被拒绝。
	rec = do(r, http.MethodPut, "/api/config/telemetry", `{"mode":"disabled","max_payload_bytes":0}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// OTLP 模式下测试草稿大小写不敏感保留 Header，以及不存在的 nil 键报错。
	var otlpAuth atomic.Value
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otlpAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer otlpSrv.Close()

	ts.eff.OTLPHeaders = map[string]string{"Authorization": "Bearer kept-tok"}
	ts.eff.OTLPHeaderNames = []string{"Authorization"}

	rec = do(r, http.MethodPost, "/api/config/telemetry/test", `{"mode":"otlp","otlp_endpoint":"`+otlpSrv.URL+`","otlp_headers":{"authorization":null}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"ok":true`)
	assert.Equal(t, "Bearer kept-tok", otlpAuth.Load())

	rec = do(r, http.MethodPost, "/api/config/telemetry/test", `{"mode":"otlp","otlp_endpoint":"`+otlpSrv.URL+`","otlp_headers":{"Missing-Header":null}}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

type rejectingAuthz struct {
	rejectAdmin bool
	rejectCSRF  bool
}

func (a rejectingAuthz) RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.rejectAdmin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "admin_required"}})
			return
		}
		c.Next()
	}
}
func (a rejectingAuthz) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.rejectCSRF {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "csrf_rejected"}})
			return
		}
		c.Next()
	}
}
func (a rejectingAuthz) RequireSession() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }

func TestTelemetryAndGC_权限与CSRF校验(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		authz rejectingAuthz
		meth  string
		path  string
	}{
		{"非管理员读取外发配置", rejectingAuthz{rejectAdmin: true}, http.MethodGet, "/api/config/telemetry"},
		{"非管理员触发GC", rejectingAuthz{rejectAdmin: true}, http.MethodPost, "/api/audit-gc/run"},
		{"缺CSRF写外发配置", rejectingAuthz{rejectCSRF: true}, http.MethodPut, "/api/config/telemetry"},
		{"缺CSRF触发GC", rejectingAuthz{rejectCSRF: true}, http.MethodPost, "/api/audit-gc/run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			api := adminapi.New(adminapi.Deps{Auth: tc.authz, Keys: &fakeKeys{}, Upstream: &fakeUpstreamStore{}})
			api.Mount(r)
			rec := do(r, tc.meth, tc.path, `{}`)
			assert.Equal(t, http.StatusForbidden, rec.Code)
		})
	}
}
