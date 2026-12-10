// Package adminapi 实现管理控制台的 HTTP API。
//
// 所有写接口要求管理员会话与 CSRF 头（ADR-0009）；读取接口要求管理员会话。
//
// 敏感值策略：上游凭证只写不读，绝不回显；调用方 API Key 例外——库中存密文，
// 列表接口由服务端解密后返回明文，支持管理员重复查看（密钥本身就是签发给
// 调用方的共享凭证，管理端可见不扩大信任边界）。任何敏感值不写入日志。
package adminapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/secrets"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/telemetry"
	"github.com/EquentR/delens/internal/upstream"
)

// Authz 是管理 API 对认证服务的依赖：中间件与当前会话。
// *auth.InitService 满足它；测试用内存替身。
type Authz interface {
	RequireAdmin() gin.HandlerFunc
	RequireCSRF() gin.HandlerFunc
	// RequireSession 要求有效会话且账号已授权（active），但不要求管理员。
	// 审计检索与运行总览对所有授权用户开放（ADR-0009 未限制为管理员）。
	RequireSession() gin.HandlerFunc
}

// UpstreamPoolStatus 提供上游账号池的实时被动熔断器状态快照。
type UpstreamPoolStatus interface {
	PoolStatus() []upstream.AccountStatus
}

// TelemetryStatusProvider 提供外部采集外发队列与计数统计。
type TelemetryStatusProvider interface {
	Stats() telemetry.Stats
}

// AuditGCRunner 提供管理员手动触发分层审计清理的能力（*auditgc.Runner 满足它）。
type AuditGCRunner interface {
	RunNow(ctx context.Context) (store.AuditGCResult, error)
}

type auditGCStore interface {
	GetStatus(ctx context.Context) (store.AuditGCStatus, error)
}

type telemetryStore interface {
	Get(ctx context.Context) (store.TelemetrySettings, error)
	GetEffective(ctx context.Context) (store.EffectiveTelemetrySettings, error)
	Save(ctx context.Context, in store.TelemetryInput) (store.TelemetrySettings, error)
}

// API 是管理 API 的处理器集合。
type API struct {
	auth                   Authz
	keys                   keyStore
	policyGroups           policyGroupStore
	upstream               upstreamStore
	upstreamPool           UpstreamPoolStatus
	defaultUpstreamTimeout time.Duration
	rules                  ruleStore
	categories             categoryStore
	profiles               profileStore
	config                 configStore
	settings               settingsStore
	observed               observedStore
	observedCache          ObservedCacheResetter
	audit                  auditStore
	auditGC                auditGCStore
	auditGCRunner          AuditGCRunner
	telemetry              telemetryStore
	telemetryStatus        TelemetryStatusProvider
	status                 StatusProvider
	appKey                 []byte // 用于加解密 API Key
	logger                 *zap.Logger
}

// keyStore 是 API Key 仓储的最小接口（*store.APIKeyStore 满足它）。
type keyStore interface {
	CreateWithPolicyGroup(ctx context.Context, keyHash []byte, keyEncrypted []byte, name string, createdBy int64, policyGroupID *int64) (store.APIKey, error)
	List(ctx context.Context) ([]store.APIKey, error)
	SetPolicyGroup(ctx context.Context, id int64, policyGroupID *int64) (store.APIKey, error)
	Disable(ctx context.Context, id int64) (store.APIKey, error)
	Enable(ctx context.Context, id int64) (store.APIKey, error)
	Delete(ctx context.Context, id int64) error
}

// upstreamStore 是上游账号池仓储的最小接口（*store.UpstreamStore 满足它）。
type upstreamStore interface {
	List(ctx context.Context) ([]store.UpstreamAccount, error)
	Get(ctx context.Context, id int64) (store.UpstreamAccount, error)
	EffectiveAccount(ctx context.Context, id int64) (store.EffectiveUpstreamAccount, error)
	Create(ctx context.Context, in store.UpstreamAccountInput) (store.UpstreamAccount, error)
	Update(ctx context.Context, id int64, in store.UpstreamAccountInput) (store.UpstreamAccount, error)
	SetEnabled(ctx context.Context, id int64, enabled bool) (store.UpstreamAccount, error)
	Delete(ctx context.Context, id int64) error
}

// Deps 是管理 API 的依赖。
type Deps struct {
	Auth         Authz
	Keys         keyStore
	PolicyGroups policyGroupStore
	Upstream     upstreamStore
	UpstreamPool UpstreamPoolStatus
	// DefaultUpstreamTimeout 是账号 timeout_ms 为 0 时的测试探测默认超时；<=0 时回退 10s。
	DefaultUpstreamTimeout time.Duration
	Rules                  ruleStore
	Categories             categoryStore
	Profiles               profileStore
	Config                 configStore
	Settings               settingsStore
	Observed               observedStore
	ObservedCache          ObservedCacheResetter
	Audit                  auditStore
	AuditGC                auditGCStore
	AuditGCRunner          AuditGCRunner
	Telemetry              telemetryStore
	TelemetryStatus        TelemetryStatusProvider
	// Status 提供配置生效状态；为 nil 时状态接口返回 unknown。
	Status StatusProvider
	// AppKey 用于加解密 API Key，base64 编码的 32 字节密钥。
	AppKey []byte
	Logger *zap.Logger
}

// New 创建管理 API。
func New(deps Deps) *API {
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &API{
		auth: deps.Auth, keys: deps.Keys, policyGroups: deps.PolicyGroups,
		upstream: deps.Upstream, upstreamPool: deps.UpstreamPool,
		defaultUpstreamTimeout: deps.DefaultUpstreamTimeout,
		rules:                  deps.Rules, categories: deps.Categories, profiles: deps.Profiles,
		config: deps.Config, settings: deps.Settings, observed: deps.Observed, observedCache: deps.ObservedCache,
		audit: deps.Audit, auditGC: deps.AuditGC, auditGCRunner: deps.AuditGCRunner,
		telemetry: deps.Telemetry, telemetryStatus: deps.TelemetryStatus,
		status: deps.Status, appKey: deps.AppKey, logger: logger,
	}
}

// Mount 把管理 API 挂到 Gin 引擎。全部接口要求管理员会话；写接口额外要求 CSRF。
func (a *API) Mount(r *gin.Engine) {
	admin := a.auth.RequireAdmin()
	csrf := a.auth.RequireCSRF()

	r.GET("/api/api-keys", admin, a.handleListKeys)
	r.POST("/api/api-keys", csrf, admin, a.handleCreateKey)
	r.PUT("/api/api-keys/:id/policy-group", csrf, admin, a.handleSetKeyPolicyGroup)
	r.POST("/api/api-keys/:id/disable", csrf, admin, a.handleDisableKey)
	r.POST("/api/api-keys/:id/enable", csrf, admin, a.handleEnableKey)
	r.DELETE("/api/api-keys/:id", csrf, admin, a.handleDeleteKey)

	r.GET("/api/policy-groups", admin, a.handleListPolicyGroups)
	r.POST("/api/policy-groups", csrf, admin, a.handleCreatePolicyGroup)
	r.PUT("/api/policy-groups/:id", csrf, admin, a.handleUpdatePolicyGroup)
	r.DELETE("/api/policy-groups/:id", csrf, admin, a.handleDeletePolicyGroup)

	r.GET("/api/upstreams", admin, a.handleListUpstreams)
	r.POST("/api/upstreams", csrf, admin, a.handleCreateUpstream)
	r.POST("/api/upstreams/test", csrf, admin, a.handleTestDraftUpstream)
	r.PUT("/api/upstreams/:id", csrf, admin, a.handleUpdateUpstream)
	r.DELETE("/api/upstreams/:id", csrf, admin, a.handleDeleteUpstream)
	r.POST("/api/upstreams/:id/enable", csrf, admin, a.handleEnableUpstream)
	r.POST("/api/upstreams/:id/disable", csrf, admin, a.handleDisableUpstream)
	r.POST("/api/upstreams/:id/test", csrf, admin, a.handleTestSavedUpstream)

	r.GET("/api/rules", admin, a.handleListRules)
	r.PUT("/api/rules/:id", csrf, admin, a.handlePutRule)
	r.DELETE("/api/rules/:id", csrf, admin, a.handleDeleteRule)

	r.GET("/api/categories", admin, a.handleListCategories)
	r.GET("/api/categories/:code", admin, a.handleGetCategory)
	r.POST("/api/categories", csrf, admin, func(c *gin.Context) { a.writeCategory(c, true) })
	r.PUT("/api/categories/:code", csrf, admin, func(c *gin.Context) { a.writeCategory(c, false) })
	r.DELETE("/api/categories/:code", csrf, admin, a.handleDeleteCategory)

	r.GET("/api/profiles", admin, a.handleListProfiles)
	r.PUT("/api/profiles", csrf, admin, a.handlePutProfile)
	r.DELETE("/api/profiles/:protocol/:kind/:question_id", csrf, admin, a.handleDeleteProfile)

	r.POST("/api/config/import", csrf, admin, a.handleConfigImport)
	r.GET("/api/config/export", admin, a.handleConfigExport)
	r.GET("/api/config/status", admin, a.handleConfigStatus)
	r.GET("/api/config/injection-mode", admin, a.handleGetInjectionMode)
	r.PUT("/api/config/injection-mode", csrf, admin, a.handlePutInjectionMode)
	r.GET("/api/config/sampling", admin, a.handleGetSampling)
	r.PUT("/api/config/sampling", csrf, admin, a.handlePutSampling)
	r.GET("/api/config/audit-settings", admin, a.handleGetAuditSettings)
	r.PUT("/api/config/audit-settings", csrf, admin, a.handlePutAuditSettings)
	r.GET("/api/audit-gc/status", admin, a.handleGetAuditGCStatus)
	r.POST("/api/audit-gc/run", csrf, admin, a.handleRunAuditGC)
	r.GET("/api/config/telemetry", admin, a.handleGetTelemetry)
	r.PUT("/api/config/telemetry", csrf, admin, a.handlePutTelemetry)
	r.POST("/api/config/telemetry/test", csrf, admin, a.handleTestTelemetry)
	r.GET("/api/telemetry/status", admin, a.handleGetTelemetryStatus)

	r.GET("/api/observed-questions", admin, a.handleListObservedQuestions)
	r.DELETE("/api/observed-questions", csrf, admin, a.handleDeleteObservedQuestions)

	r.GET("/api/audit-events", a.auth.RequireSession(), a.handleListAuditEvents)
	r.GET("/api/audit-events/payload", admin, a.handleGetAuditPayload)
	r.GET("/api/overview", a.auth.RequireSession(), a.handleOverview)
}

func apiError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func (a *API) internalError(c *gin.Context, err error) {
	a.logger.Error("管理 API 请求处理失败", zap.String("path", c.Request.URL.Path), zap.String("error_type", errTypeName(err)))
	apiError(c, http.StatusInternalServerError, "internal_error", "服务内部错误")
}

func errTypeName(err error) string {
	if err == nil {
		return ""
	}
	// 只记录错误的动态类型名，不记录其文本（可能携带地址、配置细节）。
	return typeOf(err)
}

func typeOf(err error) string {
	t := "error"
	if err != nil {
		t = strings.TrimPrefix(strings.TrimPrefix(fmt.Sprintf("%T", err), "*"), "internal/")
	}
	return t
}

// apiKeyAAD 是调用方 API Key 加密的 AAD 前缀（格式 delens/apikey/v<version>）。
// 与上游凭证、OIDC 配置的密文互不可搬用（secrets.Cipher 的 AAD 约束）。
const apiKeyAAD = "delens/apikey/v1"

// keyCipher 返回 API Key 加解密用的 secrets.Cipher；appKey 缺失或长度不符时返回错误。
func (a *API) keyCipher() (*secrets.Cipher, error) {
	return secrets.New(a.appKey)
}

// encryptKey 加密 API Key 明文，返回 secrets.Cipher 的二进制格式（nonce‖密文）。
func (a *API) encryptKey(plaintext string) ([]byte, error) {
	cph, err := a.keyCipher()
	if err != nil {
		return nil, err
	}
	return cph.Encrypt(apiKeyAAD, []byte(plaintext))
}

// decryptKey 解密 API Key 密文。优先按当前格式（secrets.Cipher，AAD）解密；
// 失败时回退尝试加密归一前的旧格式（hex 编码的 nonce‖GCM，无 AAD）——
// 旧格式密钥签发后即不再产生，但已落库的历史密文必须仍能还原明文。
func (a *API) decryptKey(ciphertext []byte) (string, error) {
	cph, err := a.keyCipher()
	if err != nil {
		return "", err
	}
	if pt, err := cph.Decrypt(apiKeyAAD, ciphertext); err == nil {
		return string(pt), nil
	}
	return decryptLegacyHex(ciphertext, a.appKey)
}

// decryptLegacyHex 解密加密归一前的旧格式密文：hex(nonce‖AES-256-GCM(plaintext))，无 AAD。
// 输入是落库的字节——旧代码把 hex 字符串本身作为 bytea 写入，因此先按 ASCII hex 解码。
func decryptLegacyHex(blob, key []byte) (string, error) {
	raw, err := hex.DecodeString(string(blob))
	if err != nil {
		return "", errors.New("无法解密密钥")
	}
	if len(key) != 32 {
		return "", errors.New("APP_KEY 必须是 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", errors.New("无法解密密钥")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", errors.New("无法解密密钥")
	}
	ns := gcm.NonceSize()
	if len(raw) < ns+gcm.Overhead() {
		return "", errors.New("无法解密密钥")
	}
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("无法解密密钥")
	}
	return string(pt), nil
}

// --- 调用方 API Key ---

type createKeyRequest struct {
	Name          string `json:"name"`
	PolicyGroupID *int64 `json:"policy_group_id"`
}

func (a *API) handleCreateKey(c *gin.Context) {
	var req createKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if len(req.Name) > 128 {
		apiError(c, http.StatusBadRequest, "invalid_request", "名称过长（最多 128 字符）")
		return
	}
	if req.PolicyGroupID != nil && *req.PolicyGroupID <= 0 {
		apiError(c, http.StatusBadRequest, "invalid_request", "policy_group_id 必须为正整数")
		return
	}
	plaintext, err := callerkey.Generate()
	if err != nil {
		a.internalError(c, err)
		return
	}
	// 使用 APP_KEY 加密密钥（secrets.Cipher 二进制格式）
	encrypted, err := a.encryptKey(plaintext)
	if err != nil {
		a.internalError(c, err)
		return
	}
	var createdBy int64
	if sess, ok := auth.SessionFromContext(c); ok && sess != nil {
		createdBy = sess.User.ID
	}
	meta, err := a.keys.CreateWithPolicyGroup(c.Request.Context(), callerkey.Hash(plaintext), encrypted, req.Name, createdBy, req.PolicyGroupID)
	if err != nil {
		if errors.Is(err, store.ErrPolicyGroupNotFound) {
			apiError(c, http.StatusBadRequest, "invalid_request", "所选策略组不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	// 返回一次性明文；之后通过 List 接口获取时会自动解密
	c.JSON(http.StatusCreated, gin.H{
		"id":                meta.ID,
		"name":              meta.Name,
		"key":               plaintext,
		"policy_group_id":   meta.PolicyGroupID,
		"policy_group_name": meta.PolicyGroupName,
		"created_at":        meta.CreatedAt,
	})
}

func (a *API) handleListKeys(c *gin.Context) {
	list, err := a.keys.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}

	// 解密密钥：将 key_encrypted 解密后返回作为 key 字段
	type keyResp struct {
		ID              int64       `json:"id"`
		Name            string      `json:"name"`
		Status          string      `json:"status"`
		PolicyGroupID   *int64      `json:"policy_group_id"`
		PolicyGroupName string      `json:"policy_group_name"`
		CreatedBy       *int64      `json:"created_by"`
		CreatedAt       interface{} `json:"created_at"`
		DisabledAt      interface{} `json:"disabled_at"`
		Key             string      `json:"key"`
	}

	resp := make([]keyResp, len(list))
	for i, key := range list {
		resp[i] = keyResp{
			ID: key.ID, Name: key.Name, Status: key.Status,
			PolicyGroupID: key.PolicyGroupID, PolicyGroupName: key.PolicyGroupName,
			CreatedBy: key.CreatedBy, CreatedAt: key.CreatedAt, DisabledAt: key.DisabledAt,
		}

		// 解密密钥：密文存在且可解密时返回明文，否则留空（前端不展示查看入口）。
		if len(key.KeyEncrypted) > 0 {
			decrypted, err := a.decryptKey(key.KeyEncrypted)
			if err != nil {
				a.logger.Warn("解密密钥失败", zap.Int64("key_id", key.ID), zap.String("error_type", errTypeName(err)))
			} else {
				resp[i].Key = decrypted
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{"api_keys": resp})
}

type setKeyPolicyGroupRequest struct {
	PolicyGroupID *int64 `json:"policy_group_id"`
}

func (a *API) handleSetKeyPolicyGroup(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	var req setKeyPolicyGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if req.PolicyGroupID != nil && *req.PolicyGroupID <= 0 {
		apiError(c, http.StatusBadRequest, "invalid_request", "policy_group_id 必须为正整数")
		return
	}
	meta, err := a.keys.SetPolicyGroup(c.Request.Context(), id, req.PolicyGroupID)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAPIKeyNotFound):
			apiError(c, http.StatusNotFound, "not_found", "API 密钥不存在")
		case errors.Is(err, store.ErrPolicyGroupNotFound):
			apiError(c, http.StatusBadRequest, "invalid_request", "所选策略组不存在")
		default:
			a.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_key": meta})
}

func (a *API) handleDisableKey(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	meta, err := a.keys.Disable(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrAPIKeyNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "API 密钥不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_key": meta})
}

func (a *API) handleEnableKey(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	meta, err := a.keys.Enable(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrAPIKeyNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "API 密钥不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_key": meta})
}

func (a *API) handleDeleteKey(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	err := a.keys.Delete(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrAPIKeyNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "API 密钥不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func parseID(c *gin.Context, param string) (int64, bool) {
	raw := c.Param(param)
	if raw == "" {
		apiError(c, http.StatusBadRequest, "invalid_request", "id 无效")
		return 0, false
	}
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			apiError(c, http.StatusBadRequest, "invalid_request", "id 无效")
			return 0, false
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "invalid_request", "id 无效")
		return 0, false
	}
	return id, true
}
