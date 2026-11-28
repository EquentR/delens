package auth

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	// SessionCookieName 是会话 Cookie 的名称，值为 256 位随机令牌（库中只存哈希）。
	SessionCookieName = "delens_session"
	// LoginCookieName 是登录流程的浏览器绑定 Cookie：把 state 绑定到发起登录的浏览器（ADR-0003 附录 B.5）。
	LoginCookieName = "delens_login"
	// loginCookiePath 限定绑定 Cookie 只随 /auth/* 请求发送。
	loginCookiePath = "/auth"
)

// setCookie 写入一个 HttpOnly、Secure、SameSite=Lax 的 Cookie。
// Lax 允许 IdP 回调这类顶层 GET 跳转携带 Cookie，同时阻止跨站子请求与跨站 POST。
func setCookie(c *gin.Context, name, value, path string, maxAgeSeconds int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAgeSeconds,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *InitService) setLoginCookie(c *gin.Context, binding string) {
	setCookie(c, LoginCookieName, binding, loginCookiePath, int(s.opts.FlowTTL.Seconds()))
}

func (s *InitService) clearLoginCookie(c *gin.Context) {
	setCookie(c, LoginCookieName, "", loginCookiePath, -1)
}
