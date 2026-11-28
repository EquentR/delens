package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	// InitTokenHeader 是携带一次性初始化令牌的请求头。
	InitTokenHeader = "X-Init-Token"
	// maxInitBodyBytes 是初始化请求体上限。
	maxInitBodyBytes = 64 << 10
)

// Mount 把初始化相关路由与 /auth/* 守卫挂到 Gin 引擎上。必须在注册其他路由前调用，
// 因为守卫是引擎级中间件（对未命中的 /auth/* 路径同样生效）。
//
//   - GET  /api/init/status    阶段名，始终可读，不含敏感信息
//   - POST /api/init/oidc      提交配置（需 X-Init-Token；active 后 404）
//   - POST /api/init/verify    开始验证登录（需 X-Init-Token；active 后 404）
//   - GET  /auth/callback      configured_unverified 阶段的验证登录回调
//
// /auth/* 在非 active 时一律 409（G3），仅 configured_unverified 阶段的 GET /auth/callback 例外。
func (s *InitService) Mount(r *gin.Engine) {
	r.Use(s.authGuard())
	r.GET("/api/init/status", s.handleStatus)
	r.POST("/api/init/oidc", s.handleSubmit)
	r.POST("/api/init/verify", s.handleVerify)
	r.GET("/auth/callback", s.handleCallback)
}

func (s *InitService) authGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if p != "/auth" && !strings.HasPrefix(p, "/auth/") {
			c.Next()
			return
		}
		state, err := s.Status(c.Request.Context())
		if err != nil {
			s.internalError(c, err)
			return
		}
		switch {
		case state == StateActive:
			c.Next()
		case state == StateConfiguredUnverified && c.Request.Method == http.MethodGet && p == "/auth/callback":
			c.Next()
		default:
			apiError(c, http.StatusConflict, "oidc_not_active", ErrNotActive.Error())
		}
	}
}

func (s *InitService) handleStatus(c *gin.Context) {
	state, err := s.Status(c.Request.Context())
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": state})
}

// initPayload 是 POST /api/init/oidc 的请求体。client secret 只写不读。
type initPayload struct {
	Issuer           string `json:"issuer"`
	ClientID         string `json:"client_id"`
	ClientSecret     string `json:"client_secret"`
	RedirectURI      string `json:"redirect_uri"`
	TenantConstraint string `json:"tenant_constraint"`
}

func (s *InitService) handleSubmit(c *gin.Context) {
	var p initPayload
	dec := newStrictDecoder(c)
	if err := dec.Decode(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON 或包含未知字段")
		return
	}
	err := s.Submit(c.Request.Context(), InitRequest{
		Token:            c.GetHeader(InitTokenHeader),
		Issuer:           p.Issuer,
		ClientID:         p.ClientID,
		ClientSecret:     p.ClientSecret,
		RedirectURI:      p.RedirectURI,
		TenantConstraint: p.TenantConstraint,
	})
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": StateConfiguredUnverified})
}

func (s *InitService) handleVerify(c *gin.Context) {
	authURL, err := s.StartVerification(c.Request.Context(), c.GetHeader(InitTokenHeader))
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"authorization_url": authURL})
}

func (s *InitService) handleCallback(c *gin.Context) {
	state, err := s.Status(c.Request.Context())
	if err != nil {
		s.internalError(c, err)
		return
	}
	if state == StateActive {
		// 普通登录回调由 TASK-20 实现。
		apiError(c, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}
	q := c.Request.URL.Query()
	if q.Get("error") != "" {
		// 不回显提供方返回的错误描述。
		apiError(c, http.StatusBadRequest, "callback_invalid", "身份提供方返回了错误，验证登录未完成")
		return
	}
	if q.Get("code") == "" || q.Get("state") == "" {
		apiError(c, http.StatusBadRequest, "callback_invalid", "回调缺少 code 或 state")
		return
	}
	res, err := s.CompleteAuthorization(c.Request.Context(), q.Get("state"), q.Get("code"))
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	// 已验证身份此处不回显；验证者成为首个管理员由 TASK-20 接管。
	_ = res
	c.JSON(http.StatusOK, gin.H{"state": StateActive, "verified": true})
}

// writeServiceError 把服务错误映射为 HTTP 响应。未识别的错误只记日志，响应保持通用。
func (s *InitService) writeServiceError(c *gin.Context, err error) {
	var verr *ValidationError
	var cerr *CallbackError
	switch {
	case errors.Is(err, ErrNotFound):
		apiError(c, http.StatusNotFound, "not_found", ErrNotFound.Error())
	case errors.Is(err, ErrInvalidToken):
		apiError(c, http.StatusUnauthorized, "invalid_init_token", ErrInvalidToken.Error())
	case errors.Is(err, ErrRateLimited):
		c.Header("Retry-After", strconv.Itoa(int(s.opts.TokenFailureWindow.Seconds())))
		apiError(c, http.StatusTooManyRequests, "rate_limited", ErrRateLimited.Error())
	case errors.Is(err, ErrConflict):
		apiError(c, http.StatusConflict, "conflict", ErrConflict.Error())
	case errors.Is(err, ErrNotConfigured):
		apiError(c, http.StatusConflict, "not_configured", ErrNotConfigured.Error())
	case errors.Is(err, ErrBusy):
		apiError(c, http.StatusServiceUnavailable, "busy", ErrBusy.Error())
	case errors.As(err, &verr):
		apiError(c, http.StatusBadRequest, "invalid_config", verr.Msg)
	case errors.As(err, &cerr):
		apiError(c, http.StatusBadRequest, "callback_invalid", cerr.Error())
	default:
		s.internalError(c, err)
	}
}

func (s *InitService) internalError(c *gin.Context, err error) {
	s.logger.Error("OIDC 初始化请求处理失败", zap.String("path", c.Request.URL.Path), zap.String("error_type", errTypeName(err)))
	apiError(c, http.StatusInternalServerError, "internal_error", "服务内部错误")
}

func apiError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

// newStrictDecoder 返回有体积上限、拒绝未知字段的 JSON 解码器。
func newStrictDecoder(c *gin.Context) *json.Decoder {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxInitBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	return dec
}

// errTypeName 返回错误的类型名。底层错误的文本可能带有请求参数，因此日志中不记录其内容。
func errTypeName(err error) string { return fmt.Sprintf("%T", err) }
