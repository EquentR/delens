//go:build integration

package auth_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() { gin.SetMode(gin.ReleaseMode) }

// httpEnv 是挂载了初始化路由的测试引擎。
type httpEnv struct {
	*testEnv
	h http.Handler
}

func newHTTPEnv(t *testing.T) *httpEnv {
	t.Helper()
	e := newEnv(t)
	r := gin.New()
	e.svc.Mount(r)
	return &httpEnv{testEnv: e, h: r}
}

func (e *httpEnv) do(method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func (e *httpEnv) initBody(mod func(m map[string]string)) string {
	m := map[string]string{
		"issuer":            e.idp.Issuer(),
		"client_id":         e.idp.ClientID,
		"client_secret":     e.idp.ClientSecret,
		"redirect_uri":      testRedirectURI,
		"tenant_constraint": "",
	}
	if mod != nil {
		mod(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (e *httpEnv) tokenHeader() map[string]string { return map[string]string{"X-Init-Token": e.token} }

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), "响应体：%s", w.Body.String())
	return m
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	m := decode(t, w)
	errObj, ok := m["error"].(map[string]any)
	require.True(t, ok, "应为统一错误格式：%s", w.Body.String())
	return errObj["code"].(string)
}

func TestHTTP_status只返回阶段(t *testing.T) {
	e := newHTTPEnv(t)
	w := e.do(http.MethodGet, "/api/init/status", "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, map[string]any{"state": "uninitialized"}, decode(t, w))
}

func TestHTTP_提交配置的令牌与限速(t *testing.T) {
	e := newHTTPEnv(t)
	body := e.initBody(nil)

	w := e.do(http.MethodPost, "/api/init/oidc", body, nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "缺少令牌")
	assert.Equal(t, "invalid_init_token", errCode(t, w))

	w = e.do(http.MethodPost, "/api/init/oidc", body, map[string]string{"X-Init-Token": "wrong"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	for i := 0; i < 3; i++ { // 累计 5 次失败
		e.do(http.MethodPost, "/api/init/oidc", body, map[string]string{"X-Init-Token": "wrong"})
	}
	w = e.do(http.MethodPost, "/api/init/oidc", body, e.tokenHeader())
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "限速窗口内正确令牌也被拒绝")
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
	assert.Equal(t, "rate_limited", errCode(t, w))
}

func TestHTTP_提交配置成功且响应不含secret(t *testing.T) {
	e := newHTTPEnv(t)
	w := e.do(http.MethodPost, "/api/init/oidc", e.initBody(nil), e.tokenHeader())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, map[string]any{"state": "configured_unverified"}, decode(t, w))
	assert.NotContains(t, w.Body.String(), e.idp.ClientSecret)
	assert.NotContains(t, w.Header().Get("X-Init-Token"), e.token)

	// status 也不含任何配置内容。
	w = e.do(http.MethodGet, "/api/init/status", "", nil)
	assert.Equal(t, map[string]any{"state": "configured_unverified"}, decode(t, w))
}

func TestHTTP_提交配置的请求错误(t *testing.T) {
	e := newHTTPEnv(t)
	tests := []struct {
		name string
		body string
		code string
	}{
		{"不是 JSON", "not-json", "invalid_request"},
		{"包含未知字段", `{"issuer":"x","extra":1}`, "invalid_request"},
		{"请求体过大", `{"issuer":"` + strings.Repeat("a", 128*1024) + `"}`, "invalid_request"},
		{"校验失败（缺 client id）", e.initBody(func(m map[string]string) { m["client_id"] = "" }), "invalid_config"},
		{"discovery 不一致", e.initBody(func(m map[string]string) { m["issuer"] = e.idp.Issuer() + "/other" }), "invalid_config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := e.do(http.MethodPost, "/api/init/oidc", tt.body, e.tokenHeader())
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, tt.code, errCode(t, w))
			assert.NotContains(t, w.Body.String(), e.idp.ClientSecret)
		})
	}
}

func TestHTTP_验证登录与激活后入口关闭(t *testing.T) {
	e := newHTTPEnv(t)
	require.Equal(t, http.StatusOK, e.do(http.MethodPost, "/api/init/oidc", e.initBody(nil), e.tokenHeader()).Code)

	// 令牌错误。
	w := e.do(http.MethodPost, "/api/init/verify", "", map[string]string{"X-Init-Token": "wrong"})
	require.Equal(t, http.StatusUnauthorized, w.Code)

	w = e.do(http.MethodPost, "/api/init/verify", "", e.tokenHeader())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	authURL, _ := decode(t, w)["authorization_url"].(string)
	require.NotEmpty(t, authURL)
	assert.NotContains(t, authURL, e.idp.ClientSecret)
	// 验证登录同样把 state 绑定到浏览器：响应下发 HttpOnly 绑定 Cookie，回调必须回送。
	var bind *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "delens_login" {
			bind = c
		}
	}
	require.NotNil(t, bind)
	assert.True(t, bind.HttpOnly && bind.Secure)
	assert.Equal(t, http.SameSiteLaxMode, bind.SameSite)

	cb := e.idp.Login(t, authURL)
	target := "/auth/callback?" + url.Values{"code": {cb.Get("code")}, "state": {cb.Get("state")}}.Encode()
	w = e.do(http.MethodGet, target, "", map[string]string{"Cookie": "delens_login=" + bind.Value})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, map[string]any{"state": "active", "verified": true}, decode(t, w))
	assert.NotContains(t, w.Body.String(), "user1@example.com", "响应不回显身份细节")

	// 激活后：初始化接口 404，status 仍可读。
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/init/oidc"},
		{http.MethodPost, "/api/init/verify"},
	} {
		w = e.do(tc.method, tc.path, e.initBody(nil), e.tokenHeader())
		assert.Equal(t, http.StatusNotFound, w.Code, tc.path)
		assert.Equal(t, "not_found", errCode(t, w))
	}
	w = e.do(http.MethodGet, "/api/init/status", "", nil)
	assert.Equal(t, map[string]any{"state": "active"}, decode(t, w))
}

func TestHTTP_回调校验失败返回400(t *testing.T) {
	e := newHTTPEnv(t)
	require.Equal(t, http.StatusOK, e.do(http.MethodPost, "/api/init/oidc", e.initBody(nil), e.tokenHeader()).Code)

	w := e.do(http.MethodGet, "/auth/callback?code=x&state=forged", "", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "callback_invalid", errCode(t, w))

	w = e.do(http.MethodGet, "/auth/callback", "", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, "缺少 code/state")

	w = e.do(http.MethodGet, "/auth/callback?error=access_denied&error_description=SECRET-TEXT", "", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.NotContains(t, w.Body.String(), "SECRET-TEXT", "不回显提供方返回的描述")
}

func TestHTTP_非active时auth路径返回409(t *testing.T) {
	e := newHTTPEnv(t)
	for _, state := range []string{"uninitialized", "configured_unverified"} {
		if state == "configured_unverified" {
			require.Equal(t, http.StatusOK, e.do(http.MethodPost, "/api/init/oidc", e.initBody(nil), e.tokenHeader()).Code)
		}
		for _, path := range []string{"/auth/login", "/auth/anything/else", "/auth"} {
			w := e.do(http.MethodGet, path, "", nil)
			assert.Equal(t, http.StatusConflict, w.Code, "%s %s", state, path)
			assert.Equal(t, "oidc_not_active", errCode(t, w))
		}
	}
	// uninitialized 之外，回调只在 configured_unverified 阶段对验证流程开放；此处已是 configured_unverified。
}

func TestHTTP_uninitialized时回调也是409(t *testing.T) {
	e := newHTTPEnv(t)
	w := e.do(http.MethodGet, "/auth/callback?code=x&state=y", "", nil)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestHTTP_active后回调由登录流程接管(t *testing.T) {
	e := newHTTPEnv(t)
	require.Equal(t, http.StatusOK, e.do(http.MethodPost, "/api/init/oidc", e.initBody(nil), e.tokenHeader()).Code)
	_, err := e.verifyFlow(t)
	require.NoError(t, err)

	w := e.do(http.MethodGet, "/auth/callback?code=x&state=y", "", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, "active 阶段的回调按登录流程校验：未知 state 被拒绝")
	assert.Equal(t, "callback_invalid", errCode(t, w))
}
