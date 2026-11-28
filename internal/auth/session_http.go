package auth

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	// CSRFHeader 是状态变更请求必须携带的自定义请求头（值为 "1"）。
	// 跨站表单与简单请求无法添加自定义头；跨站 fetch 添加自定义头会触发 CORS 预检，
	// 而本服务不返回任何 CORS 许可头，预检失败，请求不会发出。
	CSRFHeader = "X-DeLens-CSRF"

	sessionKey = "delens.auth.session"
	// reauthURL 是需要重新认证时提示前端使用的入口。
	reauthURL = "/auth/login?reauth=1"
)

// SessionFromContext 取出中间件放入的会话。只有经过 RequireLogin/RequireSession/RequireAdmin 的处理器才有。
func SessionFromContext(c *gin.Context) (*Session, bool) {
	v, ok := c.Get(sessionKey)
	if !ok {
		return nil, false
	}
	sess, ok := v.(*Session)
	return sess, ok
}

func sessionToken(c *gin.Context) string {
	tok, _ := c.Cookie(SessionCookieName)
	return tok
}

// authenticate 校验会话 Cookie。失败时已写出 401（并清除无效的 Cookie）或 500，返回 false。
func (s *InitService) authenticate(c *gin.Context) (*Session, bool) {
	if sess, ok := SessionFromContext(c); ok {
		return sess, true
	}
	sess, err := s.LoadSession(c.Request.Context(), sessionToken(c))
	if err != nil {
		if errors.Is(err, ErrUnauthenticated) {
			setCookie(c, SessionCookieName, "", "/", -1)
			apiError(c, http.StatusUnauthorized, "unauthenticated", ErrUnauthenticated.Error())
			return nil, false
		}
		s.internalError(c, err)
		return nil, false
	}
	c.Set(sessionKey, sess)
	return sess, true
}

// RequireLogin 要求有效会话，但不要求账号已被授权：用户状态为 pending 也放行。
// 仅用于让待授权用户查看自身状态（GET /api/me）。
func (s *InitService) RequireLogin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := s.authenticate(c); ok {
			c.Next()
		}
	}
}

// requireActive 校验会话并要求账号已授权（active）。失败时已写出响应并返回 nil。
func (s *InitService) requireActive(c *gin.Context) *Session {
	sess, ok := s.authenticate(c)
	if !ok {
		return nil
	}
	switch sess.User.Status {
	case UserActive:
		return sess
	case UserRevoked:
		apiError(c, http.StatusForbidden, "account_revoked", ErrAccountRevoked.Error())
	default:
		apiError(c, http.StatusForbidden, "pending_authorization", "账号尚待管理员授权，暂不能访问")
	}
	return nil
}

// RequireSession 要求有效会话且账号已被授权（active）：
// 无会话 401；会话有效但账号待授权或已撤销 403。受保护接口使用它。
func (s *InitService) RequireSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.requireActive(c) != nil {
			c.Next()
		}
	}
}

// RequireAdmin 在 RequireSession 之上要求管理员：非管理员 403。
func (s *InitService) RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		sess := s.requireActive(c)
		if sess == nil {
			return
		}
		if !sess.User.IsAdmin {
			apiError(c, http.StatusForbidden, "admin_required", "需要管理员权限")
			return
		}
		c.Next()
	}
}

// RequireCSRF 对状态变更方法（非 GET/HEAD/OPTIONS）要求：
// 自定义请求头 X-DeLens-CSRF: 1，且 Content-Type 为 application/json。
// 与 SameSite=Lax Cookie 一起构成 CSRF 防护（规格 §5）。
func (s *InitService) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if c.GetHeader(CSRFHeader) != "1" {
			apiError(c, http.StatusForbidden, "csrf_rejected", "缺少必需的请求头 "+CSRFHeader+"，请求被拒绝")
			return
		}
		mt, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || mt != "application/json" {
			apiError(c, http.StatusForbidden, "csrf_rejected", "状态变更请求必须使用 application/json 内容类型")
			return
		}
		c.Next()
	}
}

// mountSession 注册登录、登出与管理接口。
func (s *InitService) mountSession(r *gin.Engine) {
	r.GET("/auth/login", s.handleLogin)
	r.POST("/auth/logout", s.RequireCSRF(), s.handleLogout)

	r.GET("/api/me", s.RequireLogin(), s.handleMe)
	r.GET("/api/users", s.RequireAdmin(), s.handleUsers)
	r.POST("/api/users/:id/grant", s.RequireCSRF(), s.RequireAdmin(), s.handleGrant)
	r.POST("/api/users/:id/revoke", s.RequireCSRF(), s.RequireAdmin(), s.handleRevoke)
	r.PUT("/api/oidc", s.RequireCSRF(), s.RequireAdmin(), s.handleUpdateOIDC)
}

// handleLogin 重定向到身份提供方，并把 state 绑定到当前浏览器（HttpOnly Cookie）。
// ?reauth=1：已登录管理员的重新认证（授权请求带 max_age）。
func (s *InitService) handleLogin(c *gin.Context) {
	var (
		au  Authorization
		err error
	)
	if c.Query("reauth") == "1" {
		sess, ok := s.authenticate(c)
		if !ok {
			return
		}
		if sess.User.Status != UserActive || !sess.User.IsAdmin {
			apiError(c, http.StatusForbidden, "admin_required", "需要管理员权限")
			return
		}
		au, err = s.StartReauth(c.Request.Context())
	} else {
		au, err = s.StartLogin(c.Request.Context())
	}
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	s.setLoginCookie(c, au.Binding)
	c.Redirect(http.StatusFound, au.URL)
}

func (s *InitService) handleLogout(c *gin.Context) {
	if err := s.DestroySession(c.Request.Context(), sessionToken(c)); err != nil {
		s.internalError(c, err)
		return
	}
	setCookie(c, SessionCookieName, "", "/", -1)
	c.Status(http.StatusNoContent)
}

// finishCallback 在回调校验通过后按用途收尾：创建会话或更新认证时间。
func (s *InitService) finishCallback(c *gin.Context, res *AuthResult) {
	ctx := c.Request.Context()
	if res.Purpose == PurposeReauth {
		sess, ok := s.authenticate(c)
		if !ok {
			return
		}
		if err := s.CompleteReauth(ctx, sess, res.Identity); err != nil {
			s.writeServiceError(c, err)
			return
		}
		c.Redirect(http.StatusFound, "/")
		return
	}

	old := sessionToken(c)
	token, _, err := s.establishSession(ctx, res)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	// 新登录替换旧会话，旧令牌立即作废。
	_ = s.DestroySession(ctx, old)
	setCookie(c, SessionCookieName, token, "/", int(s.opts.SessionAbsoluteTTL.Seconds()))
	if res.Purpose == PurposeVerification {
		c.JSON(http.StatusOK, gin.H{"state": StateActive, "verified": true})
		return
	}
	c.Redirect(http.StatusFound, "/")
}

func (s *InitService) handleMe(c *gin.Context) {
	sess, _ := SessionFromContext(c)
	c.JSON(http.StatusOK, gin.H{
		"user": sess.User,
		"session": gin.H{
			"expires_at":             sess.ExpiresAt,
			"recently_authenticated": s.RecentlyAuthenticated(sess),
		},
	})
}

func (s *InitService) handleUsers(c *gin.Context) {
	users, err := s.ListUsers(c.Request.Context())
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"users": users})
}

func (s *InitService) handleGrant(c *gin.Context) {
	s.changeUser(c, s.GrantUser)
}

func (s *InitService) handleRevoke(c *gin.Context) {
	s.changeUser(c, s.RevokeUser)
}

func (s *InitService) changeUser(c *gin.Context, fn func(context.Context, int64) (User, error)) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "invalid_request", "用户 id 无效")
		return
	}
	u, err := fn(c.Request.Context(), id)
	if err != nil {
		s.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": u})
}

// handleUpdateOIDC 变更 OIDC 配置。要求管理员近期完成重新认证；
// 新配置先经 discovery 校验，失败则保留旧配置；成功后全部会话（含当前）失效。
func (s *InitService) handleUpdateOIDC(c *gin.Context) {
	sess, _ := SessionFromContext(c)
	var p initPayload
	if err := newStrictDecoder(c).Decode(&p); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON 或包含未知字段")
		return
	}
	epoch, err := s.UpdateOIDC(c.Request.Context(), sess, UpdateRequest{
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
	setCookie(c, SessionCookieName, "", "/", -1)
	s.logger.Info("OIDC 配置已变更，全部会话已失效", zap.Int64("config_epoch", epoch))
	c.JSON(http.StatusOK, gin.H{"state": StateActive, "config_epoch": epoch})
}

// writeSessionError 映射会话相关错误；未识别返回 false。
func (s *InitService) writeSessionError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		setCookie(c, SessionCookieName, "", "/", -1)
		apiError(c, http.StatusUnauthorized, "unauthenticated", ErrUnauthenticated.Error())
	case errors.Is(err, ErrAccountRevoked):
		apiError(c, http.StatusForbidden, "account_revoked", ErrAccountRevoked.Error())
	case errors.Is(err, ErrUserNotFound):
		apiError(c, http.StatusNotFound, "user_not_found", ErrUserNotFound.Error())
	case errors.Is(err, ErrLastAdmin):
		apiError(c, http.StatusConflict, "last_admin", ErrLastAdmin.Error())
	case errors.Is(err, ErrReauthRequired):
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error":      gin.H{"code": "reauth_required", "message": ErrReauthRequired.Error()},
			"reauth_url": reauthURL,
		})
	case errors.Is(err, ErrReauthMismatch):
		apiError(c, http.StatusForbidden, "reauth_mismatch", ErrReauthMismatch.Error())
	default:
		return false
	}
	return true
}
