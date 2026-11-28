//go:build integration

package auth_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jsonBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), "响应体：%s", w.Body.String())
	return m
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	e, ok := jsonBody(t, w)["error"].(map[string]any)
	require.True(t, ok, "应为统一错误格式：%s", w.Body.String())
	return e["code"].(string)
}

func meUser(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	u, ok := jsonBody(t, w)["user"].(map[string]any)
	require.True(t, ok, w.Body.String())
	return u
}

// grantSubject 授权指定 subject 的用户（用管理员浏览器）。
func grantSubject(t *testing.T, admin *browser, subject string) {
	t.Helper()
	uid := admin.e.userID(t, subject)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
}

func TestLogin_重定向到提供方并下发浏览器绑定Cookie(t *testing.T) {
	e, _ := newSessEnv(t, nil)
	b := e.newBrowser(t)

	w := b.get("/auth/login")
	require.Equal(t, http.StatusFound, w.Code)
	loc := w.Header().Get("Location")
	assert.True(t, strings.HasPrefix(loc, e.idp.Issuer()+"/authorize?"), loc)
	assert.Contains(t, loc, "code_challenge_method=S256")
	assert.NotContains(t, loc, e.idp.ClientSecret)

	c := b.cookie(loginCookie)
	require.NotNil(t, c)
	assert.True(t, c.HttpOnly)
	assert.True(t, c.Secure)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
	assert.Equal(t, "/auth", c.Path)
	assert.NotContains(t, loc, c.Value, "绑定值不得出现在跳转地址中")
}

func TestLogin_回调创建会话且库中只存哈希(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	// 预置已授权的 OIDC 用户：先登录一次创建 pending 用户，再授权。
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-1").Header().Get("Location"))
	grantSubject(t, admin, "user-1")

	b := e.newBrowser(t)
	w := b.login("user-1")
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"))

	c := b.cookie(sessionCookie)
	require.NotNil(t, c, "登录成功后应下发会话 Cookie")
	assert.True(t, c.HttpOnly)
	assert.True(t, c.Secure)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
	assert.Equal(t, "/", c.Path)
	assert.Len(t, c.Value, 43, "256 位随机令牌的 base64url 编码")
	assert.Nil(t, b.cookie(loginCookie), "绑定 Cookie 用后即清除")

	// 库中只有令牌的 SHA-256，没有明文；OIDC 登录的会话标记为 oidc。
	sum := sha256.Sum256([]byte(c.Value))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = ?`, sum[:]))
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = ?`, []byte(c.Value)))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = ? AND auth_source = 'oidc'`, sum[:]))
}

func TestMiddleware_401与403区分且为中文(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-2").Header().Get("Location"))
	grantSubject(t, admin, "user-2")
	require.Equal(t, http.StatusFound, pending.login("user-2").Code) // 授权后登录成功
	// 再造一个真正的 pending 用户。
	p2 := e.newBrowser(t)
	require.Equal(t, "/pending", p2.login("user-3").Header().Get("Location"))

	anon := e.newBrowser(t)
	active := e.newBrowser(t)
	require.Equal(t, http.StatusFound, active.login("user-2").Code)

	tests := []struct {
		name   string
		b      *browser
		path   string
		status int
		code   string
	}{
		{"未登录访问 me", anon, "/api/me", http.StatusUnauthorized, "unauthenticated"},
		{"未登录访问受保护接口", anon, "/probe/session", http.StatusUnauthorized, "unauthenticated"},
		{"未登录访问管理接口", anon, "/probe/admin", http.StatusUnauthorized, "unauthenticated"},
		{"已授权用户访问受保护接口", active, "/probe/session", http.StatusOK, ""},
		{"管理员访问管理接口", admin, "/probe/admin", http.StatusOK, ""},
		{"普通用户访问管理接口", active, "/probe/admin", http.StatusForbidden, "admin_required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := tt.b.get(tt.path)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.code != "" {
				assert.Equal(t, tt.code, errorCode(t, w))
				msg := jsonBody(t, w)["error"].(map[string]any)["message"].(string)
				assert.Regexp(t, `[\p{Han}]`, msg, "错误消息应为中文")
			}
		})
	}

	t.Run("伪造的会话 Cookie 返回 401", func(t *testing.T) {
		w := anon.raw(http.MethodGet, "/api/me", "", map[string]string{"Cookie": sessionCookie + "=forged-token"})
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
}

func TestLogout_销毁会话(t *testing.T) {
	// newSessEnv 注册管理员后即自动登录（注册即登录），b 就是带会话的管理员浏览器。
	e, b := newSessEnv(t, nil)
	token := b.cookie(sessionCookie).Value
	require.NotEmpty(t, token)

	w := b.api(http.MethodPost, "/auth/logout", "")
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, b.cookie(sessionCookie))
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions`))

	// 旧令牌即使被截获也已失效。
	stolen := e.newBrowser(t)
	w = stolen.raw(http.MethodGet, "/api/me", "", map[string]string{"Cookie": sessionCookie + "=" + token})
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 登出幂等。
	assert.Equal(t, http.StatusNoContent, b.api(http.MethodPost, "/auth/logout", "").Code)
}

func TestCallback_浏览器绑定在HTTP层生效(t *testing.T) {
	e, _ := newSessEnv(t, nil)

	t.Run("攻击者的回调在受害者浏览器上完成被拒绝", func(t *testing.T) {
		attacker := e.newBrowser(t)
		w := attacker.get("/auth/login")
		require.Equal(t, http.StatusFound, w.Code)
		u, _ := url.Parse(w.Header().Get("Location"))
		q := u.Query()
		q.Set("login_hint", "attacker")
		u.RawQuery = q.Encode()
		cb := e.idp.Login(t, u.String())

		victim := e.newBrowser(t) // 没有攻击者的绑定 Cookie
		w = victim.get("/auth/callback?" + url.Values{"code": {cb.Get("code")}, "state": {cb.Get("state")}}.Encode())
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "callback_invalid", errorCode(t, w))
		assert.Nil(t, victim.cookie(sessionCookie))
		// 攻击者的回调不得创建 OIDC 会话（管理员注册时的本地会话不受影响）。
		assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'oidc'`))
	})

	t.Run("提供方返回错误时不创建会话", func(t *testing.T) {
		b := e.newBrowser(t)
		w := b.get("/auth/callback?error=access_denied&error_description=SECRET-TEXT")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.NotContains(t, w.Body.String(), "SECRET-TEXT")
	})
}
