package adminapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/store"
)

// ruleStore 是规则仓储的最小接口（*store.RuleStore 满足它）。
type ruleStore interface {
	Load(ctx context.Context) (int64, []rules.Definition, error)
	Upsert(ctx context.Context, def rules.Definition) (int64, error)
	Delete(ctx context.Context, id string) (int64, error)
}

// categoryStore 是分类仓储的最小接口。
type categoryStore interface {
	List(ctx context.Context) ([]risk.Category, error)
	Get(ctx context.Context, code string) (risk.Category, error)
	Create(ctx context.Context, c risk.Category) (int64, error)
	Update(ctx context.Context, c risk.Category) (int64, error)
	Delete(ctx context.Context, code string) (int64, error)
}

// profileStore 是问题档案仓储的最小接口。
type profileStore interface {
	List(ctx context.Context) ([]risk.Profile, error)
	Put(ctx context.Context, p risk.Profile) (int64, error)
	Delete(ctx context.Context, protocol domain.Protocol, questionID string, kind domain.QuestionKind) (int64, error)
}

// configStore 是整体配置导入导出的仓储接口（*store.ConfigStore 满足它）。
type configStore interface {
	Apply(ctx context.Context, set store.ConfigSet, opts store.ApplyOptions) (store.ApplySummary, error)
	Load(ctx context.Context) (store.ConfigState, error)
	Export(ctx context.Context) (store.ConfigState, error)
}

// settingsStore 是全局配置仓储接口（*store.SettingsStore 满足它）。
type settingsStore interface {
	GetInjectionMode(ctx context.Context) (domain.InjectionMode, error)
	SetInjectionMode(ctx context.Context, mode domain.InjectionMode) (int64, error)
}

// observedStore 是调用方目标题观测缓存仓储接口（*store.ObservedQuestionStore 满足它）。
type observedStore interface {
	List(ctx context.Context, filter store.ObservedFilter) ([]store.ObservedQuestion, error)
	Delete(ctx context.Context, protocol domain.Protocol, questionID string, kind domain.QuestionKind) error
	Clear(ctx context.Context) error
}

// ObservedCacheResetter 用于在删除/清空观测缓存后同步重置内存去重表（*store.QuestionObserver 满足它）。
type ObservedCacheResetter interface {
	ResetCache()
}

// StatusProvider 提供配置生效状态（由装配层基于快照持有者与热更新监听器实现）。
type StatusProvider interface {
	// SnapshotStatus 返回当前实例生效的快照版本、构建时间与加载告警。
	SnapshotStatus(ctx context.Context) (version int64, builtAt time.Time, ready bool, warnings []string)
}

func writeStoreError(c *gin.Context, err error) bool {
	var catRef *store.ErrCategoryReferenced
	switch {
	case errors.Is(err, store.ErrRuleNotFound):
		apiError(c, http.StatusNotFound, "not_found", "规则不存在")
	case errors.Is(err, store.ErrRuleCategoryNotFound):
		apiError(c, http.StatusBadRequest, "invalid_reference", err.Error())
	case errors.Is(err, store.ErrCategoryNotFound):
		apiError(c, http.StatusNotFound, "not_found", "分类不存在")
	case errors.Is(err, store.ErrCategoryExists):
		apiError(c, http.StatusConflict, "conflict", "分类 code 已存在")
	case errors.As(err, &catRef):
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{
			"error":      gin.H{"code": "category_referenced", "message": catRef.Error()},
			"references": catRef.References,
		})
	case errors.Is(err, store.ErrProfileNotFound):
		apiError(c, http.StatusNotFound, "not_found", "问题档案不存在")
	default:
		return false
	}
	return true
}

// --- 规则 ---

func (a *API) handleListRules(c *gin.Context) {
	_, defs, err := a.rules.Load(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"rules": defs})
}

type rulePayload struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Pattern      string `json:"pattern"`
	Enabled      bool   `json:"enabled"`
	CategoryCode string `json:"category_code"`
	Priority     int    `json:"priority"`
}

func (p rulePayload) definition() rules.Definition {
	return rules.Definition{
		ID: p.ID, Kind: rules.Kind(p.Kind), Pattern: p.Pattern,
		Enabled: p.Enabled, CategoryCode: p.CategoryCode, Priority: p.Priority,
	}
}

func (a *API) handlePutRule(c *gin.Context) {
	var p rulePayload
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	def := p.definition()
	if def.ID == "" {
		def.ID = c.Param("id")
	}
	if def.ID != c.Param("id") {
		apiError(c, http.StatusBadRequest, "invalid_request", "路径与请求体的规则 id 不一致")
		return
	}
	if _, err := a.rules.Upsert(c.Request.Context(), def); err != nil {
		var verr *store.RuleValidationError
		if errors.As(err, &verr) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":    gin.H{"code": "invalid_rule", "message": verr.Error()},
				"problems": ruleProblems(verr),
			})
			return
		}
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"rule": def, "saved": true})
}

func ruleProblems(verr *store.RuleValidationError) []string {
	out := make([]string, 0, len(verr.Errors))
	for _, e := range verr.Errors {
		out = append(out, e.Error())
	}
	return out
}

func (a *API) handleDeleteRule(c *gin.Context) {
	if _, err := a.rules.Delete(c.Request.Context(), c.Param("id")); err != nil {
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// --- 分类 ---

func (a *API) handleListCategories(c *gin.Context) {
	cats, err := a.categories.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"categories": cats})
}

func (a *API) handleGetCategory(c *gin.Context) {
	cat, err := a.categories.Get(c.Request.Context(), c.Param("code"))
	if err != nil {
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"category": cat})
}

func (a *API) writeCategory(c *gin.Context, create bool) {
	var cat risk.Category
	if err := c.ShouldBindJSON(&cat); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if !create && cat.Code != c.Param("code") {
		apiError(c, http.StatusBadRequest, "invalid_request", "路径与请求体的分类 code 不一致")
		return
	}
	var err error
	if create {
		_, err = a.categories.Create(c.Request.Context(), cat)
	} else {
		_, err = a.categories.Update(c.Request.Context(), cat)
	}
	if err != nil {
		var verr *store.CategoryValidationError
		if errors.As(err, &verr) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":    gin.H{"code": "invalid_category", "message": verr.Error()},
				"problems": reportProblems(verr.Report),
			})
			return
		}
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"category": cat, "saved": true})
}

func reportProblems(r risk.Report) []string {
	var out []string
	for _, ex := range r.Excluded {
		for _, is := range ex.Issues {
			out = append(out, is.String())
		}
	}
	return out
}

func (a *API) handleDeleteCategory(c *gin.Context) {
	if _, err := a.categories.Delete(c.Request.Context(), c.Param("code")); err != nil {
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// --- 问题档案 ---

func (a *API) handleListProfiles(c *gin.Context) {
	profiles, err := a.profiles.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profiles": profiles})
}

func (a *API) handlePutProfile(c *gin.Context) {
	var p risk.Profile
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if _, err := a.profiles.Put(c.Request.Context(), p); err != nil {
		var verr *store.ProfileValidationError
		if errors.As(err, &verr) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":    gin.H{"code": "invalid_profile", "message": verr.Error()},
				"problems": reportProblems(verr.Report),
			})
			return
		}
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": p, "saved": true})
}

func (a *API) handleDeleteProfile(c *gin.Context) {
	protocol := domain.Protocol(c.Param("protocol"))
	kind := domain.QuestionKind(c.Param("kind"))
	// question_id 可能含斜杠以外的特殊字符，经路径参数传入。
	questionID := c.Param("question_id")
	if _, err := a.profiles.Delete(c.Request.Context(), protocol, questionID, kind); err != nil {
		if writeStoreError(c, err) {
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// --- 全局注入模式 ---

func (a *API) handleGetInjectionMode(c *gin.Context) {
	if a.settings == nil {
		c.JSON(http.StatusOK, gin.H{"injection_mode": domain.InjectionModeAppend})
		return
	}
	mode, err := a.settings.GetInjectionMode(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"injection_mode": mode})
}

type injectionModePayload struct {
	InjectionMode domain.InjectionMode `json:"injection_mode"`
}

func (a *API) handlePutInjectionMode(c *gin.Context) {
	if a.settings == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "全局配置仓储未启用")
		return
	}
	var p injectionModePayload
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if !domain.ValidInjectionMode(p.InjectionMode) {
		apiError(c, http.StatusBadRequest, "invalid_injection_mode", "全局注入模式非法：只能是 append、replace 或 full_replace")
		return
	}
	if _, err := a.settings.SetInjectionMode(c.Request.Context(), p.InjectionMode); err != nil {
		if errors.Is(err, store.ErrInvalidInjectionMode) {
			apiError(c, http.StatusBadRequest, "invalid_injection_mode", err.Error())
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"injection_mode": p.InjectionMode, "saved": true})
}

// auditSettingsStore 是可选的审计留存开关仓储接口（*store.SettingsStore 满足它）。
type auditSettingsStore interface {
	GetCaptureTriggeredPayload(ctx context.Context) (bool, error)
	SetCaptureTriggeredPayload(ctx context.Context, enabled bool) (int64, error)
}

// fullAuditSettingsStore 扩展支持分层保留天数配置（*store.SettingsStore 满足它）。
type fullAuditSettingsStore interface {
	GetAuditSettings(ctx context.Context) (store.AuditSettings, error)
	SetAuditSettings(ctx context.Context, cfg store.AuditSettings) (int64, error)
}

// samplingSettingsStore 是可选的盲测采样率仓储接口（*store.SettingsStore 满足它）。
type samplingSettingsStore interface {
	GetBlindSampleRate(ctx context.Context) (float64, error)
	SetBlindSampleRate(ctx context.Context, rate float64) (int64, error)
}

func (a *API) handleGetSampling(c *gin.Context) {
	ss, ok := a.settings.(samplingSettingsStore)
	if !ok || ss == nil {
		c.JSON(http.StatusOK, gin.H{"blind_sample_rate": 0.0})
		return
	}
	rate, err := ss.GetBlindSampleRate(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"blind_sample_rate": rate})
}

type samplingPayload struct {
	BlindSampleRate *float64 `json:"blind_sample_rate"`
}

func (a *API) handlePutSampling(c *gin.Context) {
	ss, ok := a.settings.(samplingSettingsStore)
	if !ok || ss == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "全局配置仓储未启用")
		return
	}
	var p samplingPayload
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if p.BlindSampleRate == nil || !store.ValidSampleRate(*p.BlindSampleRate) {
		apiError(c, http.StatusBadRequest, "invalid_sample_rate", store.ErrInvalidSampleRate.Error())
		return
	}
	if _, err := ss.SetBlindSampleRate(c.Request.Context(), *p.BlindSampleRate); err != nil {
		if errors.Is(err, store.ErrInvalidSampleRate) {
			apiError(c, http.StatusBadRequest, "invalid_sample_rate", err.Error())
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"blind_sample_rate": *p.BlindSampleRate, "saved": true})
}

func (a *API) handleGetAuditSettings(c *gin.Context) {
	if fs, ok := a.settings.(fullAuditSettingsStore); ok && fs != nil {
		cfg, err := fs.GetAuditSettings(c.Request.Context())
		if err != nil {
			a.internalError(c, err)
			return
		}
		c.JSON(http.StatusOK, cfg)
		return
	}
	as, ok := a.settings.(auditSettingsStore)
	if !ok || as == nil {
		c.JSON(http.StatusOK, store.AuditSettings{
			CaptureTriggeredPayload: false,
			RetentionLongDays:       store.DefaultRetentionLongDays,
			RetentionShortDays:      store.DefaultRetentionShortDays,
		})
		return
	}
	enabled, err := as.GetCaptureTriggeredPayload(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, store.AuditSettings{
		CaptureTriggeredPayload: enabled,
		RetentionLongDays:       store.DefaultRetentionLongDays,
		RetentionShortDays:      store.DefaultRetentionShortDays,
	})
}

type auditSettingsPayload struct {
	CaptureTriggeredPayload *bool `json:"capture_triggered_payload"`
	RetentionLongDays       *int  `json:"retention_long_days"`
	RetentionShortDays      *int  `json:"retention_short_days"`
}

func (a *API) handlePutAuditSettings(c *gin.Context) {
	if a.settings == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "全局配置仓储未启用")
		return
	}
	var p auditSettingsPayload
	if err := c.ShouldBindJSON(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if fs, ok := a.settings.(fullAuditSettingsStore); ok && fs != nil {
		cur, err := fs.GetAuditSettings(c.Request.Context())
		if err != nil {
			a.internalError(c, err)
			return
		}
		if p.CaptureTriggeredPayload != nil {
			cur.CaptureTriggeredPayload = *p.CaptureTriggeredPayload
		}
		if p.RetentionLongDays != nil {
			if !store.ValidRetentionDays(*p.RetentionLongDays) {
				apiError(c, http.StatusBadRequest, "invalid_retention_days", store.ErrInvalidRetentionDays.Error())
				return
			}
			cur.RetentionLongDays = *p.RetentionLongDays
		}
		if p.RetentionShortDays != nil {
			if !store.ValidRetentionDays(*p.RetentionShortDays) {
				apiError(c, http.StatusBadRequest, "invalid_retention_days", store.ErrInvalidRetentionDays.Error())
				return
			}
			cur.RetentionShortDays = *p.RetentionShortDays
		}
		if _, err := fs.SetAuditSettings(c.Request.Context(), cur); err != nil {
			if errors.Is(err, store.ErrInvalidRetentionDays) {
				apiError(c, http.StatusBadRequest, "invalid_retention_days", err.Error())
				return
			}
			a.internalError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"capture_triggered_payload": cur.CaptureTriggeredPayload,
			"retention_long_days":       cur.RetentionLongDays,
			"retention_short_days":      cur.RetentionShortDays,
			"saved":                     true,
		})
		return
	}

	as, ok := a.settings.(auditSettingsStore)
	if !ok || as == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "全局配置仓储未启用")
		return
	}
	enabled := false
	if p.CaptureTriggeredPayload != nil {
		enabled = *p.CaptureTriggeredPayload
	}
	if _, err := as.SetCaptureTriggeredPayload(c.Request.Context(), enabled); err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"capture_triggered_payload": enabled, "saved": true})
}

// --- 调用方目标题观测缓存 ---

func (a *API) handleListObservedQuestions(c *gin.Context) {
	if a.observed == nil {
		c.JSON(http.StatusOK, gin.H{"observed_questions": []store.ObservedQuestion{}})
		return
	}
	filter := store.ObservedFilter{
		Protocol: domain.Protocol(c.Query("protocol")),
		Kind:     domain.QuestionKind(c.Query("kind")),
		Query:    c.Query("q"),
	}
	items, err := a.observed.List(c.Request.Context(), filter)
	if err != nil {
		a.internalError(c, err)
		return
	}
	if items == nil {
		items = []store.ObservedQuestion{}
	}
	c.JSON(http.StatusOK, gin.H{"observed_questions": items})
}

func (a *API) handleDeleteObservedQuestions(c *gin.Context) {
	if a.observed == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "观测缓存仓储未启用")
		return
	}
	protocol := domain.Protocol(c.Query("protocol"))
	questionID := c.Query("question_id")
	kind := domain.QuestionKind(c.Query("kind"))
	if protocol != "" || questionID != "" || kind != "" {
		if protocol == "" || questionID == "" || kind == "" {
			apiError(c, http.StatusBadRequest, "invalid_request", "删除单条观测记录需同时提供 protocol、question_id 与 kind")
			return
		}
		if err := a.observed.Delete(c.Request.Context(), protocol, questionID, kind); err != nil {
			a.internalError(c, err)
			return
		}
		if a.observedCache != nil {
			a.observedCache.ResetCache()
		}
		c.JSON(http.StatusOK, gin.H{"deleted": true})
		return
	}
	if err := a.observed.Clear(c.Request.Context()); err != nil {
		a.internalError(c, err)
		return
	}
	if a.observedCache != nil {
		a.observedCache.ResetCache()
	}
	c.JSON(http.StatusOK, gin.H{"cleared": true})
}
