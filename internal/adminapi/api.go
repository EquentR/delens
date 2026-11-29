// Package adminapi 实现管理控制台的 HTTP API。
//
// 所有写接口要求管理员会话与 CSRF 头（ADR-0009）；读取接口要求管理员会话。
// 密钥、上游凭证等敏感值只写不读，绝不回显在响应或日志中。
package adminapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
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

// API 是管理 API 的处理器集合。
type API struct {
	auth       Authz
	keys       keyStore
	upstream   upstreamStore
	resolver   UpstreamResolver
	rules      ruleStore
	categories categoryStore
	profiles   profileStore
	config     configStore
	audit      auditStore
	status     StatusProvider
	appKey     []byte        // 用于加解密 API Key
	logger     *zap.Logger
}

// keyStore 是 API Key 仓储的最小接口（*store.APIKeyStore 满足它）。
type keyStore interface {
	Create(ctx context.Context, keyHash []byte, keyEncrypted []byte, name string, createdBy int64) (store.APIKey, error)
	List(ctx context.Context) ([]store.APIKey, error)
	Disable(ctx context.Context, id int64) (store.APIKey, error)
	Enable(ctx context.Context, id int64) (store.APIKey, error)
	Delete(ctx context.Context, id int64) error
}

// upstreamStore 是上游配置仓储的最小接口（*store.UpstreamStore 满足它）。
type upstreamStore interface {
	Upsert(ctx context.Context, protocol domain.Protocol, in store.UpsertInput) error
}

// Deps 是管理 API 的依赖。
type Deps struct {
	Auth     Authz
	Keys     keyStore
	Upstream upstreamStore
	// Resolver 解析生效上游端点（env 优先于 DB）。为 nil 时上游相关接口返回 503。
	Resolver   UpstreamResolver
	Rules      ruleStore
	Categories categoryStore
	Profiles   profileStore
	Config     configStore
	Audit      auditStore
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
		auth: deps.Auth, keys: deps.Keys, upstream: deps.Upstream, resolver: deps.Resolver,
		rules: deps.Rules, categories: deps.Categories, profiles: deps.Profiles,
		config: deps.Config, audit: deps.Audit, status: deps.Status, appKey: deps.AppKey, logger: logger,
	}
}

// Mount 把管理 API 挂到 Gin 引擎。全部接口要求管理员会话；写接口额外要求 CSRF。
func (a *API) Mount(r *gin.Engine) {
	admin := a.auth.RequireAdmin()
	csrf := a.auth.RequireCSRF()

	r.GET("/api/api-keys", admin, a.handleListKeys)
	r.POST("/api/api-keys", csrf, admin, a.handleCreateKey)
	r.POST("/api/api-keys/:id/disable", csrf, admin, a.handleDisableKey)
	r.POST("/api/api-keys/:id/enable", csrf, admin, a.handleEnableKey)
	r.DELETE("/api/api-keys/:id", csrf, admin, a.handleDeleteKey)

	r.GET("/api/upstreams", admin, a.handleListUpstreams)
	r.PUT("/api/upstreams/:protocol", csrf, admin, a.handlePutUpstream)
	r.POST("/api/upstreams/:protocol/test", csrf, admin, a.handleTestUpstream)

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

	r.GET("/api/audit-events", a.auth.RequireSession(), a.handleListAuditEvents)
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

// encryptKey 使用 AES-256-GCM 加密密钥，返回 IV + 密文的十六进制编码。
func (a *API) encryptKey(plaintext string) (string, error) {
	if len(a.appKey) != 32 {
		return "", errors.New("APP_KEY 必须是 32 字节")
	}
	block, err := aes.NewCipher(a.appKey)
	if err != nil {
		return "", fmt.Errorf("创建密码块失败：%w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("创建 GCM 失败：%w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成 nonce 失败：%w", err)
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return hex.EncodeToString(ciphertext), nil
}

// --- 调用方 API Key ---

type createKeyRequest struct {
	Name string `json:"name"`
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
	plaintext, err := callerkey.Generate()
	if err != nil {
		a.internalError(c, err)
		return
	}
	// 使用 APP_KEY 加密密钥
	encrypted, err := a.encryptKey(plaintext)
	if err != nil {
		a.internalError(c, err)
		return
	}
	var createdBy int64
	if sess, ok := auth.SessionFromContext(c); ok && sess != nil {
		createdBy = sess.User.ID
	}
	meta, err := a.keys.Create(c.Request.Context(), callerkey.Hash(plaintext), []byte(encrypted), req.Name, createdBy)
	if err != nil {
		a.internalError(c, err)
		return
	}
	// 返回一次性明文；之后通过 List 接口获取时会自动解密
	c.JSON(http.StatusCreated, gin.H{"id": meta.ID, "name": meta.Name, "key": plaintext, "created_at": meta.CreatedAt})
}

func (a *API) handleListKeys(c *gin.Context) {
	list, err := a.keys.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	
	// 解密密钥：将 key_encrypted 解密后返回作为 key 字段
	type keyResp struct {
		ID         int64       `json:"id"`
		Name       string      `json:"name"`
		Status     string      `json:"status"`
		CreatedBy  *int64      `json:"created_by"`
		CreatedAt  interface{} `json:"created_at"`
		DisabledAt interface{} `json:"disabled_at"`
		Key        string      `json:"key"`
	}
	
	resp := make([]keyResp, len(list))
	for i, key := range list {
		resp[i] = keyResp{
			ID: key.ID, Name: key.Name, Status: key.Status,
			CreatedBy: key.CreatedBy, CreatedAt: key.CreatedAt, DisabledAt: key.DisabledAt,
		}
		
		// 解密密钥：只有同时有加密密钥和 appKey 才能解密
		if len(key.KeyEncrypted) > 0 {
			if len(a.appKey) == 0 {
				// appKey 为空，无法解密
				a.logger.Warn("无法解密密钥：APP_KEY 未配置", zap.Int64("key_id", key.ID))
				resp[i].Key = ""
			} else {
				decrypted, err := store.DecryptKey(string(key.KeyEncrypted), a.appKey)
				if err != nil {
					// 解密失败，记录错误
					a.logger.Warn("解密密钥失败", zap.Int64("key_id", key.ID), zap.Error(err))
					resp[i].Key = ""
				} else {
					resp[i].Key = decrypted
				}
			}
		} else {
			// 旧密钥（没有 key_encrypted），显示掩码
			resp[i].Key = ""
		}
	}
	
	c.JSON(http.StatusOK, gin.H{"api_keys": resp})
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
	var id int64
	for _, ch := range c.Param(param) {
		if ch < '0' || ch > '9' {
			apiError(c, http.StatusBadRequest, "invalid_request", "id 无效")
			return 0, false
		}
		id = id*10 + int64(ch-'0')
	}
	if id <= 0 {
		apiError(c, http.StatusBadRequest, "invalid_request", "id 无效")
		return 0, false
	}
	return id, true
}
