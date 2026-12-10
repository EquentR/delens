package adminapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/telemetry"
)

func (a *API) handleGetAuditGCStatus(c *gin.Context) {
	if a.auditGC == nil {
		c.JSON(http.StatusOK, gin.H{"status": store.AuditGCStatus{LastStatus: "idle"}})
		return
	}
	st, err := a.auditGC.GetStatus(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": st})
}

func (a *API) handleRunAuditGC(c *gin.Context) {
	if a.auditGCRunner == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "审计清理调度器未启用")
		return
	}
	res, err := a.auditGCRunner.RunNow(c.Request.Context())
	if err != nil {
		if errors.Is(err, store.ErrAuditGCAlreadyRunning) {
			apiError(c, http.StatusConflict, "already_running", err.Error())
			return
		}
		a.internalError(c, err)
		return
	}
	var st store.AuditGCStatus
	if a.auditGC != nil {
		if loaded, sErr := a.auditGC.GetStatus(c.Request.Context()); sErr == nil {
			st = loaded
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"result": gin.H{
			"trigger":          res.Trigger,
			"deleted_long":     res.DeletedLong,
			"deleted_short":    res.DeletedShort,
			"deleted_payloads": res.DeletedPayloads,
			"duration_ms":      res.DurationMS,
		},
		"status": st,
	})
}

type telemetryPayload struct {
	Mode                 *string            `json:"mode"`
	ExportScope          *string            `json:"export_scope"`
	IncludePayloads      *bool              `json:"include_payloads"`
	MaxPayloadBytes      *int               `json:"max_payload_bytes"`
	OTLPEndpoint         *string            `json:"otlp_endpoint"`
	OTLPSignal           *string            `json:"otlp_signal"`
	OTLPEncoding         *string            `json:"otlp_encoding"`
	OTLPHeaders          map[string]*string `json:"otlp_headers"`
	LangfuseBaseURL      *string            `json:"langfuse_base_url"`
	LangfusePublicKey    *string            `json:"langfuse_public_key"`
	LangfuseSecretKey    *string            `json:"langfuse_secret_key"`
	LangfuseExportScores *bool              `json:"langfuse_export_scores"`
}

func (a *API) handleGetTelemetry(c *gin.Context) {
	if a.telemetry == nil {
		c.JSON(http.StatusOK, gin.H{"telemetry": store.TelemetrySettings{
			Mode:            store.TelemetryModeDisabled,
			ExportScope:     store.TelemetryScopeHitOnly,
			IncludePayloads: true,
			MaxPayloadBytes: store.DefaultTelemetryMaxPayloadBytes,
			OTLPSignal:      store.OTLPSignalTraces,
			OTLPEncoding:    store.OTLPEncodingProtobuf,
			OTLPHeaderNames: []string{},
		}})
		return
	}
	cfg, err := a.telemetry.Get(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"telemetry": cfg})
}

func (a *API) handlePutTelemetry(c *gin.Context) {
	if a.telemetry == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "外部采集配置仓储未启用")
		return
	}
	var p telemetryPayload
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if p.MaxPayloadBytes != nil && (*p.MaxPayloadBytes < store.MinTelemetryMaxPayloadBytes || *p.MaxPayloadBytes > store.MaxTelemetryMaxPayloadBytes) {
		apiError(c, http.StatusBadRequest, "invalid_request", "max_payload_bytes 超出允许范围")
		return
	}
	cur, err := a.telemetry.Get(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	in := mergeTelemetryInput(cur, p)
	saved, err := a.telemetry.Save(c.Request.Context(), in)
	if err != nil {
		if errors.Is(err, store.ErrInvalidTelemetryConfig) {
			apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if errors.Is(err, store.ErrMissingAppKey) {
			apiError(c, http.StatusBadRequest, "missing_app_key", err.Error())
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"telemetry": saved, "saved": true})
}

func (a *API) handleTestTelemetry(c *gin.Context) {
	var p telemetryPayload
	if err := bindOptionalJSON(c, &p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "测试参数格式无效")
		return
	}
	if p.MaxPayloadBytes != nil && (*p.MaxPayloadBytes < store.MinTelemetryMaxPayloadBytes || *p.MaxPayloadBytes > store.MaxTelemetryMaxPayloadBytes) {
		apiError(c, http.StatusBadRequest, "invalid_request", "max_payload_bytes 超出允许范围")
		return
	}

	var base store.EffectiveTelemetrySettings
	var decryptErr error
	if a.telemetry != nil {
		eff, err := a.telemetry.GetEffective(c.Request.Context())
		if err != nil {
			// 旧密文解密失败时回退仅加载脱敏元数据，允许使用草稿中的全新凭证完成测试。
			meta, mErr := a.telemetry.Get(c.Request.Context())
			if mErr != nil {
				a.internalError(c, mErr)
				return
			}
			base = store.EffectiveTelemetrySettings{
				TelemetrySettings: meta,
				OTLPHeaders:       map[string]string{},
			}
			decryptErr = err
		} else {
			base = eff
		}
	} else {
		base = store.EffectiveTelemetrySettings{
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
		}
	}

	in := mergeTelemetryInput(base.TelemetrySettings, p)
	if decryptErr != nil && draftNeedsExistingSecret(in) {
		a.internalError(c, decryptErr)
		return
	}
	if err := store.ValidateTelemetryInput(in, len(base.OTLPHeaders) > 0, base.LangfuseSecretKey != ""); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cfg, err := buildTelemetryConfigForTest(base, in)
	if err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	res := telemetry.TestConnection(c.Request.Context(), cfg, 5*time.Second)
	c.JSON(http.StatusOK, gin.H{"result": res})
}

func draftNeedsExistingSecret(in store.TelemetryInput) bool {
	if in.Mode == store.TelemetryModeLangfuse && in.LangfuseSecretKey == nil {
		return true
	}
	if in.Mode == store.TelemetryModeOTLP {
		if in.OTLPHeaders == nil {
			return true
		}
		for _, v := range in.OTLPHeaders {
			if v == nil {
				return true
			}
		}
	}
	return false
}

func (a *API) handleGetTelemetryStatus(c *gin.Context) {
	if a.telemetryStatus == nil {
		c.JSON(http.StatusOK, gin.H{"status": telemetry.Stats{Mode: telemetry.ModeDisabled}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": a.telemetryStatus.Stats()})
}

func mergeTelemetryInput(cur store.TelemetrySettings, p telemetryPayload) store.TelemetryInput {
	in := store.TelemetryInput{
		Mode:                 cur.Mode,
		ExportScope:          cur.ExportScope,
		IncludePayloads:      cur.IncludePayloads,
		MaxPayloadBytes:      cur.MaxPayloadBytes,
		OTLPEndpoint:         cur.OTLPEndpoint,
		OTLPSignal:           cur.OTLPSignal,
		OTLPEncoding:         cur.OTLPEncoding,
		OTLPHeaders:          p.OTLPHeaders,
		LangfuseBaseURL:      cur.LangfuseBaseURL,
		LangfusePublicKey:    cur.LangfusePublicKey,
		LangfuseSecretKey:    p.LangfuseSecretKey,
		LangfuseExportScores: cur.LangfuseExportScores,
	}
	if p.Mode != nil {
		in.Mode = *p.Mode
	}
	if p.ExportScope != nil {
		in.ExportScope = *p.ExportScope
	}
	if p.IncludePayloads != nil {
		in.IncludePayloads = *p.IncludePayloads
	}
	if p.MaxPayloadBytes != nil {
		in.MaxPayloadBytes = *p.MaxPayloadBytes
	}
	if p.OTLPEndpoint != nil {
		in.OTLPEndpoint = *p.OTLPEndpoint
	}
	if p.OTLPSignal != nil {
		in.OTLPSignal = *p.OTLPSignal
	}
	if p.OTLPEncoding != nil {
		in.OTLPEncoding = *p.OTLPEncoding
	}
	if p.LangfuseBaseURL != nil {
		in.LangfuseBaseURL = *p.LangfuseBaseURL
	}
	if p.LangfusePublicKey != nil {
		in.LangfusePublicKey = *p.LangfusePublicKey
	}
	if p.LangfuseExportScores != nil {
		in.LangfuseExportScores = *p.LangfuseExportScores
	}
	return in
}

func buildTelemetryConfigForTest(base store.EffectiveTelemetrySettings, in store.TelemetryInput) (telemetry.Config, error) {
	headers := map[string]string{}
	if in.OTLPHeaders == nil {
		for k, v := range base.OTLPHeaders {
			headers[k] = v
		}
	} else {
		for k, v := range in.OTLPHeaders {
			name := strings.TrimSpace(k)
			if v == nil {
				old, ok := store.FindHeaderCaseInsensitive(base.OTLPHeaders, name)
				if !ok {
					return telemetry.Config{}, errors.New("otlp_headers 中指定保留旧值的 Header 不存在")
				}
				headers[name] = old
			} else {
				headers[name] = *v
			}
		}
	}
	secret := base.LangfuseSecretKey
	if in.LangfuseSecretKey != nil {
		secret = strings.TrimSpace(*in.LangfuseSecretKey)
	}
	return telemetry.Config{
		Mode:                 strings.TrimSpace(in.Mode),
		ExportScope:          strings.TrimSpace(in.ExportScope),
		IncludePayloads:      in.IncludePayloads,
		MaxPayloadBytes:      in.MaxPayloadBytes,
		OTLPEndpoint:         strings.TrimSpace(in.OTLPEndpoint),
		OTLPSignal:           strings.TrimSpace(in.OTLPSignal),
		OTLPEncoding:         strings.TrimSpace(in.OTLPEncoding),
		OTLPHeaders:          headers,
		LangfuseBaseURL:      strings.TrimSpace(in.LangfuseBaseURL),
		LangfusePublicKey:    strings.TrimSpace(in.LangfusePublicKey),
		LangfuseSecretKey:    secret,
		LangfuseExportScores: in.LangfuseExportScores,
	}, nil
}
