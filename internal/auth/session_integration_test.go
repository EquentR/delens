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
	"sync"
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

func TestLogin_重定向到提供方并下发浏览器绑定Cookie(t *testing.T) {
	e := newSessEnv(t, nil)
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
	e := newSessEnv(t, nil)
	b := e.newBrowser(t)

	w := b.login("admin-1")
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

	// 库中只有令牌的 SHA-256，没有明文。
	sum := sha256.Sum256([]byte(c.Value))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = ?`, sum[:]))
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = ?`, []byte(c.Value)))
}

func TestLogin_首个成功登录成为管理员_后续为pending(t *testing.T) {
	e := newSessEnv(t, nil)

	admin := e.newBrowser(t)
	require.Equal(t, http.StatusFound, admin.login("admin-1").Code)
	u := meUser(t, admin.get("/api/me"))
	assert.Equal(t, "active", u["status"])
	assert.Equal(t, true, u["is_admin"])
	assert.Equal(t, "admin-1@example.com", u["email"])

	other := e.newBrowser(t)
	require.Equal(t, http.StatusFound, other.login("user-2").Code)
	u = meUser(t, other.get("/api/me"))
	assert.Equal(t, "pending", u["status"], "pending 用户仍可查看自身状态")
	assert.Equal(t, false, u["is_admin"])

	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin`))
}

func TestMiddleware_401与403区分且为中文(t *testing.T) {
	e := newSessEnv(t, nil)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusFound, admin.login("admin-1").Code)
	pending := e.newBrowser(t)
	require.Equal(t, http.StatusFound, pending.login("user-2").Code)
	anon := e.newBrowser(t)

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
		{"pending 访问受保护接口", pending, "/probe/session", http.StatusForbidden, "pending_authorization"},
		{"pending 访问用户列表", pending, "/api/users", http.StatusForbidden, "pending_authorization"},
		{"管理员访问受保护接口", admin, "/probe/session", http.StatusOK, ""},
		{"管理员访问管理接口", admin, "/probe/admin", http.StatusOK, ""},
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

func TestLogin_并发首次登录只产生一个管理员(t *testing.T) {
	e := newSessEnv(t, nil)
	const n = 8

	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := e.newBrowser(t)
			codes[i] = b.login(fmt.Sprintf("racer-%d", i)).Code
		}()
	}
	wg.Wait()

	for i, c := range codes {
		assert.Equal(t, http.StatusFound, c, "第 %d 个登录", i)
	}
	assert.Equal(t, n, e.count(t, `SELECT count(*) FROM users`))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin`), "并发首次登录只能产生一个管理员")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE status = 'active'`))
	assert.Equal(t, n-1, e.count(t, `SELECT count(*) FROM users WHERE status = 'pending'`))
}

func TestLogin_验证者成为首个管理员(t *testing.T) {
	// 走真实的"提交配置 → 验证登录 → 回调"HTTP 流程，不经底层激活。
	e := newRawSessEnv(t, nil)
	b := e.newBrowser(t)
	hdr := map[string]string{"Content-Type": "application/json", "X-Init-Token": e.token}

	body := fmt.Sprintf(`{"issuer":%q,"client_id":%q,"client_secret":%q,"redirect_uri":%q}`,
		e.idp.Issuer(), e.idp.ClientID, e.idp.ClientSecret, testRedirectURI)
	require.Equal(t, http.StatusOK, b.raw(http.MethodPost, "/api/init/oidc", body, hdr).Code)
	w := b.raw(http.MethodPost, "/api/init/verify", "", hdr)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	u, err := url.Parse(jsonBody(t, w)["authorization_url"].(string))
	require.NoError(t, err)
	q := u.Query()
	q.Set("login_hint", "verifier-1")
	u.RawQuery = q.Encode()
	cb := e.idp.Login(t, u.String())
	w = b.get("/auth/callback?" + url.Values{"code": {cb.Get("code")}, "state": {cb.Get("state")}}.Encode())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, map[string]any{"state": "active", "verified": true}, jsonBody(t, w))

	require.NotNil(t, b.cookie(sessionCookie), "验证者同时获得会话")
	user := meUser(t, b.get("/api/me"))
	assert.Equal(t, true, user["is_admin"], "验证者成为首个管理员")
	assert.Equal(t, "active", user["status"])
	assert.Equal(t, "verifier-1", user["subject"])

	// 之后的其他用户为 pending。
	other := e.newBrowser(t)
	require.Equal(t, http.StatusFound, other.login("user-2").Code)
	assert.Equal(t, "pending", meUser(t, other.get("/api/me"))["status"])
}
