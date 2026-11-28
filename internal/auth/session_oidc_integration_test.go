//go:build integration

package auth_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth/fakeidp"
)

func (e *sessEnv) epoch(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.st.DB.Raw(`SELECT config_epoch FROM oidc_config`).Row().Scan(&n))
	return n
}

func (e *sessEnv) issuer(t *testing.T) string {
	t.Helper()
	var s string
	require.NoError(t, e.st.DB.Raw(`SELECT issuer FROM oidc_config`).Row().Scan(&s))
	return s
}

// oidcBody 构造 PUT /api/oidc 的请求体。
func oidcBody(t *testing.T, idp *fakeidp.Server, secret string) string {
	t.Helper()
	m := map[string]string{
		"issuer":            idp.Issuer(),
		"client_id":         idp.ClientID,
		"client_secret":     secret,
		"redirect_uri":      testRedirectURI,
		"tenant_constraint": "",
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return string(b)
}

func TestUpdateOIDC_需要近期重新认证(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, _ := adminAndUser(t, e)
	idp2 := fakeidp.New(t)
	body := oidcBody(t, idp2, idp2.ClientSecret)

	t.Run("普通用户与未登录者被拒", func(t *testing.T) {
		assert.Equal(t, http.StatusForbidden, user.api(http.MethodPut, "/api/oidc", body).Code)
		assert.Equal(t, http.StatusUnauthorized, e.newBrowser(t).api(http.MethodPut, "/api/oidc", body).Code)
	})

	t.Run("认证时间过期后被拒并提示重新认证入口", func(t *testing.T) {
		e.clock.Advance(6 * time.Minute) // 超过默认 5 分钟窗口，但仍在会话空闲期内
		require.Equal(t, http.StatusOK, admin.get("/api/me").Code)
		assert.False(t, jsonBody(t, admin.get("/api/me"))["session"].(map[string]any)["recently_authenticated"].(bool))

		w := admin.api(http.MethodPut, "/api/oidc", body)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Equal(t, "reauth_required", errorCode(t, w))
		assert.Equal(t, "/auth/login?reauth=1", jsonBody(t, w)["reauth_url"])
		assert.Equal(t, int64(0), e.epoch(t))
		assert.NotEqual(t, idp2.Issuer(), e.issuer(t), "被拒绝时配置不得改变")
	})

	t.Run("重新认证请求携带 max_age，完成后可变更", func(t *testing.T) {
		w := admin.get("/auth/login?reauth=1")
		require.Equal(t, http.StatusFound, w.Code)
		loc, _ := url.Parse(w.Header().Get("Location"))
		assert.Equal(t, "300", loc.Query().Get("max_age"))

		w = admin.reauth("admin-1")
		require.Equal(t, http.StatusFound, w.Code, w.Body.String())
		assert.Equal(t, "300", e.idp.AuthRequests()[len(e.idp.AuthRequests())-1].MaxAge)
		assert.True(t, jsonBody(t, admin.get("/api/me"))["session"].(map[string]any)["recently_authenticated"].(bool))

		w = admin.api(http.MethodPut, "/api/oidc", body)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

func TestReauth_校验auth_time与用户一致性(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	e.clock.Advance(6 * time.Minute)
	body := oidcBody(t, e.idp, "")
	require.Equal(t, "reauth_required", errorCode(t, admin.api(http.MethodPut, "/api/oidc", body)))

	t.Run("提供方复用旧会话返回过旧的 auth_time 被拒", func(t *testing.T) {
		e.idp.Set(func(b *fakeidp.Behavior) { b.AuthTime = e.clock.Now().Add(-time.Hour) })
		defer e.idp.Set(func(b *fakeidp.Behavior) { b.AuthTime = time.Time{} })
		w := admin.reauth("admin-1")
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "auth_time")
		assert.Equal(t, "reauth_required", errorCode(t, admin.api(http.MethodPut, "/api/oidc", body)))
	})

	t.Run("提供方不报告 auth_time 时无法完成重新认证", func(t *testing.T) {
		e.idp.Set(func(b *fakeidp.Behavior) { b.OmitAuthTime = true })
		defer e.idp.Set(func(b *fakeidp.Behavior) { b.OmitAuthTime = false })
		w := admin.reauth("admin-1")
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Equal(t, "reauth_required", errorCode(t, admin.api(http.MethodPut, "/api/oidc", body)))
	})

	t.Run("重新认证的身份必须是当前登录用户", func(t *testing.T) {
		w := admin.reauth("someone-else")
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Equal(t, "reauth_mismatch", errorCode(t, w))
		assert.Equal(t, "reauth_required", errorCode(t, admin.api(http.MethodPut, "/api/oidc", body)))
	})

	t.Run("只有管理员能发起重新认证", func(t *testing.T) {
		assert.Equal(t, http.StatusForbidden, user.get("/auth/login?reauth=1").Code)
		assert.Equal(t, http.StatusUnauthorized, e.newBrowser(t).get("/auth/login?reauth=1").Code)
	})

	t.Run("重新认证只刷新认证时间，不改变会话", func(t *testing.T) {
		before := admin.cookie(sessionCookie).Value
		require.Equal(t, http.StatusFound, admin.reauth("admin-1").Code)
		assert.Equal(t, before, admin.cookie(sessionCookie).Value)
		assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM sessions`), "管理员与用户各一个会话")
		_ = user
	})
}

func TestLogin_提供方不报告auth_time时视为未近期认证(t *testing.T) {
	e := newSessEnv(t, nil)
	e.idp.Set(func(b *fakeidp.Behavior) { b.OmitAuthTime = true })
	b := e.newBrowser(t)
	require.Equal(t, http.StatusFound, b.login("admin-1").Code)
	assert.False(t, jsonBody(t, b.get("/api/me"))["session"].(map[string]any)["recently_authenticated"].(bool))
	w := b.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, ""))
	assert.Equal(t, "reauth_required", errorCode(t, w))
}

func TestUpdateOIDC_成功后递增纪元并使全部会话失效(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)
	idp2 := fakeidp.New(t)
	idp2.Now = e.clock.Now
	idp2.ClientID = "client-2"
	idp2.ClientSecret = "SENTINEL-NEW-SECRET-9b2c"

	// 同时有一条进行中的登录流程：配置变更后必须作废。
	pending := e.newBrowser(t)
	pw := pending.get("/auth/login")
	require.Equal(t, http.StatusFound, pw.Code)
	pu, _ := url.Parse(pw.Header().Get("Location"))
	pcb := e.idp.Login(t, pu.String())

	w := admin.api(http.MethodPut, "/api/oidc", oidcBody(t, idp2, idp2.ClientSecret))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.EqualValues(t, 1, jsonBody(t, w)["config_epoch"])
	assert.NotContains(t, w.Body.String(), idp2.ClientSecret, "client secret 只写不读")
	assert.Equal(t, int64(1), e.epoch(t))
	assert.Equal(t, idp2.Issuer(), e.issuer(t))

	for name, b := range map[string]*browser{"管理员": admin, "普通用户": user} {
		assert.Equal(t, http.StatusUnauthorized, b.get("/api/me").Code, name+"的会话应失效")
	}
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions`))

	// 库中的 secret 是密文，不含明文。
	var ct []byte
	require.NoError(t, e.st.DB.Raw(`SELECT secret_ciphertext FROM oidc_config`).Row().Scan(&ct))
	assert.NotContains(t, string(ct), "SENTINEL-NEW-SECRET")

	// 配置变更前发起的授权流程作废。
	cbw := pending.get("/auth/callback?" + url.Values{"code": {pcb.Get("code")}, "state": {pcb.Get("state")}}.Encode())
	assert.Equal(t, http.StatusBadRequest, cbw.Code)
	assert.Nil(t, pending.cookie(sessionCookie))

	// 新配置下可正常登录；新 issuer 下首个成功登录者成为管理员（见 ADR-0003 附录 C）。
	e.idp = idp2
	nb := e.newBrowser(t)
	require.Equal(t, http.StatusFound, nb.login("new-admin").Code)
	assert.Equal(t, true, meUser(t, nb.get("/api/me"))["is_admin"])
}

func TestUpdateOIDC_校验失败保留旧配置(t *testing.T) {
	e := newSessEnv(t, nil)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusFound, admin.login("admin-1").Code)
	oldIssuer := e.issuer(t)
	var oldCT []byte
	require.NoError(t, e.st.DB.Raw(`SELECT secret_ciphertext FROM oidc_config`).Row().Scan(&oldCT))

	bad := fakeidp.New(t)
	bad.Set(func(b *fakeidp.Behavior) { b.DiscoveryIssuer = "https://evil.example.com" })
	broken := fakeidp.New(t)
	broken.Set(func(b *fakeidp.Behavior) { b.OmitDiscovery = []string{"jwks_uri"} })

	tests := []struct {
		name string
		body string
	}{
		{"discovery 的 issuer 不一致", oidcBody(t, bad, "s3cret")},
		{"discovery 缺少 jwks_uri", oidcBody(t, broken, "s3cret")},
		{"issuer 不是 HTTPS", `{"issuer":"http://idp.example.com","client_id":"c","client_secret":"s","redirect_uri":"` + testRedirectURI + `"}`},
		{"更换 issuer 但未提供 secret", oidcBody(t, fakeidp.New(t), "")},
		{"租户约束格式错误", `{"issuer":"` + e.idp.Issuer() + `","client_id":"c","client_secret":"s","redirect_uri":"` + testRedirectURI + `","tenant_constraint":"bad"}`},
		{"未知字段", `{"issuer":"x","extra":1}`},
		{"不是 JSON", `nope`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := admin.api(http.MethodPut, "/api/oidc", tt.body)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.NotContains(t, w.Body.String(), "s3cret")

			assert.Equal(t, oldIssuer, e.issuer(t), "校验失败必须保留旧配置")
			assert.Equal(t, int64(0), e.epoch(t), "校验失败不得递增纪元")
			var ct []byte
			require.NoError(t, e.st.DB.Raw(`SELECT secret_ciphertext FROM oidc_config`).Row().Scan(&ct))
			assert.Equal(t, oldCT, ct)
			assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "会话保持有效")
		})
	}
}

func TestUpdateOIDC_留空secret沿用旧值且仍可登录(t *testing.T) {
	e := newSessEnv(t, nil)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusFound, admin.login("admin-1").Code)

	w := admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, http.StatusUnauthorized, admin.get("/api/me").Code, "配置变更使会话失效")

	// 沿用的 secret 仍能换取令牌。
	again := e.newBrowser(t)
	require.Equal(t, http.StatusFound, again.login("admin-1").Code)
	assert.Equal(t, true, meUser(t, again.get("/api/me"))["is_admin"], "同一 issuer 下既有用户保持管理员身份")
}

func TestSession_会话纪元不一致时失效(t *testing.T) {
	// 直接递增纪元（例如另一个实例完成了配置变更），本实例上既有会话必须失效。
	e := newSessEnv(t, nil)
	b := e.newBrowser(t)
	require.Equal(t, http.StatusFound, b.login("admin-1").Code)
	require.NoError(t, e.st.DB.Exec(`UPDATE oidc_config SET config_epoch = config_epoch + 1`).Error)
	assert.Equal(t, http.StatusUnauthorized, b.get("/api/me").Code)
}

func TestSession_用户状态被外部改为撤销时会话失效(t *testing.T) {
	// 纵深防御：即使会话行未被删除（例如运维直接改库），校验会话时也检查用户状态。
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)
	require.NoError(t, e.st.DB.Exec(`UPDATE users SET status = 'revoked' WHERE id = ?`, uid).Error)
	assert.Equal(t, http.StatusUnauthorized, user.get("/probe/session").Code)
}
