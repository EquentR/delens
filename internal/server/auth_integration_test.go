//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestServer_初始化路由挂载与日志不含secret(t *testing.T) {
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
	var token string
	for _, e := range logs.All() {
		if v, ok := e.ContextMap()["init_token"].(string); ok {
			token = v
		}
	}
	require.NotEmpty(t, token)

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

	// 未初始化：status 可读，/auth/* 为 409，/api/init 下未知路径仍是 JSON 404。
	assert.Equal(t, http.StatusOK, do(http.MethodGet, "/api/init/status", "", nil).Code)
	w := do(http.MethodGet, "/auth/login", "", nil)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "oidc_not_active", errorCode(w))
	w = do(http.MethodGet, "/api/init/unknown", "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", errorCode(w))

	// 提交配置并完成验证登录。
	body := fmt.Sprintf(`{"issuer":%q,"client_id":%q,"client_secret":%q,"redirect_uri":"http://127.0.0.1:18080/auth/callback"}`,
		idp.Issuer(), idp.ClientID, idp.ClientSecret)
	hdr := map[string]string{"X-Init-Token": token}
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/api/init/oidc", body, hdr).Code)
	w = do(http.MethodPost, "/api/init/verify", "", hdr)
	require.Equal(t, http.StatusOK, w.Code)
	var v struct {
		URL string `json:"authorization_url"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
	cb := idp.Login(t, v.URL)
	var verifyBind string
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.LoginCookieName {
			verifyBind = c.Value
		}
	}
	require.NotEmpty(t, verifyBind)
	w = do(http.MethodGet, "/auth/callback?code="+cb.Get("code")+"&state="+cb.Get("state"), "",
		map[string]string{"Cookie": auth.LoginCookieName + "=" + verifyBind})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// active 后：初始化接口 404；未知的 /auth/* 路径走 JSON 404（而不是 409）。
	assert.Equal(t, http.StatusNotFound, do(http.MethodPost, "/api/init/oidc", body, hdr).Code)
	w = do(http.MethodGet, "/auth/unknown", "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", errorCode(w))

	// 登录：经 server.New 挂载的 /auth/login → 假 IdP → /auth/callback → /api/me。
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
	var sessionToken string
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			sessionToken = c.Value
		}
	}
	require.NotEmpty(t, sessionToken)
	w = do(http.MethodGet, "/api/me", "", map[string]string{"Cookie": auth.SessionCookieName + "=" + sessionToken})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), sessionToken)

	// 全部日志（含访问日志）不得出现 client secret、授权码、会话令牌与绑定值；初始化令牌只出现在启动日志。
	for _, e := range logs.All() {
		line := e.Message
		for k, val := range e.ContextMap() {
			if k == "init_token" {
				continue
			}
			line += fmt.Sprintf(" %s=%v", k, val)
		}
		assert.NotContains(t, line, idp.ClientSecret)
		assert.NotContains(t, line, cb.Get("code"))
		assert.NotContains(t, line, token)
		assert.NotContains(t, line, sessionToken)
		assert.NotContains(t, line, bindCookie)
	}
}
