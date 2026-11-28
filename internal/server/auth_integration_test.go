//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/auth/fakeidp"
	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestServer_认证路由挂载与日志不含敏感信息(t *testing.T) {
	st := storetest.NewMigratedStore(t)
	core, logs := observer.New(zap.DebugLevel)
	logger := zap.New(core)
	key := make([]byte, 32)
	crypto, err := auth.NewCrypto(key)
	require.NoError(t, err)
	svc, err := auth.NewInitService(auth.Options{Store: st, Crypto: crypto, Logger: logger, AllowInsecureLoopback: true})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, svc.Bootstrap(ctx))

	h := server.New(config.Config{}, server.Deps{Logger: logger, Auth: svc})
	idp := fakeidp.New(t)
	do := func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	errorCode := func(w *httptest.ResponseRecorder) string {
		var m struct{ Error struct{ Code string } }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), w.Body.String())
		return m.Error.Code
	}
	csrf := map[string]string{"Content-Type": "application/json", "X-DeLens-CSRF": "1"}

	// 未注册、未配置 OIDC：status 可读且 has_users=false；OIDC 登录入口 409；未知路径 JSON 404。
	w := do(http.MethodGet, "/api/init/status", "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var st1 struct {
		State    string `json:"state"`
		HasUsers bool   `json:"has_users"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &st1))
	assert.Equal(t, "unconfigured", st1.State)
	assert.False(t, st1.HasUsers)

	w = do(http.MethodGet, "/auth/login", "", nil)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "oidc_not_active", errorCode(w))
	w = do(http.MethodGet, "/api/init/unknown", "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", errorCode(w))

	// 注册首个本地管理员。
	const password = "server-it-password-9"
	w = do(http.MethodPost, "/api/init/register", `{"username":"admin-1","password":"`+password+`"}`, csrf)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// 本地登录。
	w = do(http.MethodPost, "/api/auth/login", `{"username":"admin-1","password":"`+password+`"}`, csrf)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var sessionToken string
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			sessionToken = c.Value
		}
	}
	require.NotEmpty(t, sessionToken)
	authd := map[string]string{"Content-Type": "application/json", "X-DeLens-CSRF": "1", "Cookie": auth.SessionCookieName + "=" + sessionToken}

	// 管理员配置 OIDC。
	body := fmt.Sprintf(`{"issuer":%q,"client_id":%q,"client_secret":%q,"redirect_uri":"http://127.0.0.1:18080/auth/callback"}`,
		idp.Issuer(), idp.ClientID, idp.ClientSecret)
	require.Equal(t, http.StatusOK, do(http.MethodPut, "/api/oidc", body, authd).Code)

	// OIDC 登录：/auth/login → 假 IdP → /auth/callback。新用户为 pending：重定向到待授权页，不签发会话。
	loginW := do(http.MethodGet, "/auth/login", "", nil)
	require.Equal(t, http.StatusFound, loginW.Code)
	var bindCookie string
	for _, c := range loginW.Result().Cookies() {
		if c.Name == auth.LoginCookieName {
			bindCookie = c.Value
		}
	}
	require.NotEmpty(t, bindCookie)
	lcb := idp.Login(t, loginW.Header().Get("Location"))
	w = do(http.MethodGet, "/auth/callback?code="+lcb.Get("code")+"&state="+lcb.Get("state"), "",
		map[string]string{"Cookie": auth.LoginCookieName + "=" + bindCookie})
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	assert.Equal(t, "/pending", w.Header().Get("Location"))
	for _, c := range w.Result().Cookies() {
		assert.NotEqual(t, auth.SessionCookieName, c.Name, "pending 用户不签发会话")
	}

	// /api/me 与未知 /auth/* 路径行为。
	w = do(http.MethodGet, "/api/me", "", map[string]string{"Cookie": auth.SessionCookieName + "=" + sessionToken})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), sessionToken)
	w = do(http.MethodGet, "/auth/unknown", "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", errorCode(w))
	_ = url.Values{}

	// 全部日志（含访问日志）不得出现 client secret、授权码、会话令牌、密码与绑定值。
	for _, e := range logs.All() {
		line := e.Message
		for k, val := range e.ContextMap() {
			line += fmt.Sprintf(" %s=%v", k, val)
		}
		assert.NotContains(t, line, idp.ClientSecret)
		assert.NotContains(t, line, lcb.Get("code"))
		assert.NotContains(t, line, sessionToken)
		assert.NotContains(t, line, bindCookie)
		assert.NotContains(t, line, password)
	}
}
