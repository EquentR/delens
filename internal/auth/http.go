package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	// maxInitBodyBytes 是认证相关请求体的上限。
	maxInitBodyBytes = 64 << 10
)

// Mount 把认证相关路由与 /auth/* 守卫挂到 Gin 引擎上。必须在注册其他路由前调用，
// 因为守卫是引擎级中间件（对未命中的 /auth/* 路径同样生效）。
//
//   - GET  /api/init/status    初始化状态：{"state", "has_users"}，始终可读
//   - POST /api/init/register  注册首个本地管理员（无用户时开放；已有用户后 404）
//   - POST /api/auth/login     本地用户名+密码登录
//   - GET  /auth/callback      OIDC 授权回调（登录与重新认证）
//
// 登录、会话与用户管理接口见 mountSession。
// /auth/* 在 OIDC 非 active 时一律 409（ADR-0003 附录 D.6）。
func (s *InitService) Mount(r *gin.Engine) {
	r.Use(s.authGuard())
	r.GET("/api/init/status", s.handleStatus)
	r.POST("/api/init/register", s.RequireCSRF(), s.handleRegister)
	r.POST("/api/auth/login", s.RequireCSRF(), s.handleLocalLogin)
	r.GET("/auth/callback", s.handleCallback)
	s.mountSession(r)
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
		if state == StateActive {
			c.Next()
		} else {
			apiError(c, http.StatusConflict, "oidc_not_active", ErrNotActive.Error())
		}
	}
}

// handleStatus 报告初始化与 OIDC 状态：
// state 为 OIDC 状态（unconfigured/active）；has_users 为 false 时前端进入注册页。
func (s *InitService) handleStatus(c *gin.Context) {
	state, err := s.Status(c.Request.Context())
	if err != nil {
		s.internalError(c, err)
		return
	}
	has, err := s.HasUsers(c.Request.Context())
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": state, "has_users": has})
}

// registerPayload 是 POST /api/init/register 的请求体。
type registerPayload struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *InitService) handleRegister(c *gin.Context) {
	var p registerPayload
	if err := newStrictDecoder(c).Decode(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON 或包含未知字段")
		return
	}
	user, err := s.RegisterLocalAdmin(c.Request.Context(), p.Username, p.Password)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	// 注册即登录：用户刚设置密码，立即要求重新输入没有意义（ADR-0003 附录 D.2 的隐含意图）。
	token, _, err := s.LoginLocal(c.Request.Context(), p.Username, p.Password)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	s.setCookie(c, SessionCookieName, token, "/", int(s.opts.SessionAbsoluteTTL.Seconds()))
	c.JSON(http.StatusCreated, gin.H{"user": user})
}

// loginPayload 是 POST /api/auth/login 的请求体。
type loginPayload struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *InitService) handleLocalLogin(c *gin.Context) {
	var p loginPayload
	if err := newStrictDecoder(c).Decode(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON 或包含未知字段")
		return
	}
	ctx := c.Request.Context()
	old := sessionToken(c)
	token, user, err := s.LoginLocal(ctx, p.Username, p.Password)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	// 新登录替换旧会话，旧令牌立即作废。
	_ = s.DestroySession(ctx, old)
	s.setCookie(c, SessionCookieName, token, "/", int(s.opts.SessionAbsoluteTTL.Seconds()))
	c.JSON(http.StatusOK, gin.H{"user": user})
}

func (s *InitService) handleCallback(c *gin.Context) {
	q := c.Request.URL.Query()
	if q.Get("error") != "" {
		// 不回显提供方返回的错误描述。
		s.clearLoginCookie(c)
		apiError(c, http.StatusBadRequest, "callback_invalid", "身份提供方返回了错误，登录未完成")
		return
	}
	if q.Get("code") == "" || q.Get("state") == "" {
		apiError(c, http.StatusBadRequest, "callback_invalid", "回调缺少 code 或 state")
		return
	}
	binding, _ := c.Cookie(LoginCookieName)
	s.clearLoginCookie(c)
	res, err := s.CompleteAuthorization(c.Request.Context(), q.Get("state"), q.Get("code"), binding)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	// 已验证身份不回显；用户与会话在 finishCallback 中落库。
	s.finishCallback(c, res)
}

// writeServiceError 把服务错误映射为 HTTP 响应。未识别的错误只记日志，响应保持通用。
func (s *InitService) writeServiceError(c *gin.Context, err error) {
	var verr *ValidationError
	var cerr *CallbackError
	if s.writeSessionError(c, err) {
		return
	}
	switch {
	case errors.Is(err, ErrNotFound):
		apiError(c, http.StatusNotFound, "not_found", ErrNotFound.Error())
	case errors.Is(err, ErrInvalidCredentials):
		apiError(c, http.StatusUnauthorized, "invalid_credentials", ErrInvalidCredentials.Error())
	case errors.Is(err, ErrPendingAuthorization):
		apiError(c, http.StatusForbidden, "pending_authorization", ErrPendingAuthorization.Error())
	case errors.Is(err, ErrNotActive):
		apiError(c, http.StatusConflict, "oidc_not_active", ErrNotActive.Error())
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
	s.logger.Error("认证请求处理失败", zap.String("path", c.Request.URL.Path), zap.String("error_type", errTypeName(err)))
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
