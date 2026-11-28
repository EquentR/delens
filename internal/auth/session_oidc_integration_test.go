//go:build integration

package auth_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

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

func TestUpdateOIDC_变更后OIDC流程作废且会话按来源失效(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, _ := adminAndUser(t, e, admin)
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
	assert.NotContains(t, w.Body.String(), idp2.ClientSecret, "client secret 只写不读")
	assert.Equal(t, idp2.Issuer(), e.issuer(t))

	assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "管理员的本地会话不受影响")
	assert.Equal(t, http.StatusUnauthorized, user.get("/api/me").Code, "OIDC 会话失效")
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'oidc'`))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'local'`))

	// 库中的 secret 是密文，不含明文。
	var ct []byte
	require.NoError(t, e.st.DB.Raw(`SELECT secret_ciphertext FROM oidc_config`).Row().Scan(&ct))
	assert.NotContains(t, string(ct), "SENTINEL-NEW-SECRET")

	// 配置变更前发起的授权流程作废。
	cbw := pending.get("/auth/callback?" + url.Values{"code": {pcb.Get("code")}, "state": {pcb.Get("state")}}.Encode())
	assert.Equal(t, http.StatusBadRequest, cbw.Code)
	assert.Nil(t, pending.cookie(sessionCookie))
}

func TestSession_OIDC会话纪元不一致时失效而本地会话豁免(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, _ := adminAndUser(t, e, admin)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)

	// 直接递增纪元（例如另一个实例完成了配置变更），OIDC 会话必须失效；本地会话豁免。
	require.NoError(t, e.st.DB.Exec(`UPDATE oidc_config SET config_epoch = config_epoch + 1`).Error)
	assert.Equal(t, http.StatusUnauthorized, user.get("/api/me").Code, "OIDC 会话跟随 config_epoch")
	assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "本地会话不受 OIDC 纪元变更影响")
}

func TestSession_用户状态被外部改为撤销时会话失效(t *testing.T) {
	// 纵深防御：即使会话行未被删除（例如运维直接改库），校验会话时也检查用户状态。
	e, admin := newSessEnv(t, nil)
	user, uid := adminAndUser(t, e, admin)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)
	require.NoError(t, e.st.DB.Exec(`UPDATE users SET status = 'revoked' WHERE id = ?`, uid).Error)
	assert.Equal(t, http.StatusUnauthorized, user.get("/probe/session").Code)
}

func TestUpdateOIDC_校验失败保留旧配置(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	oldIssuer := e.issuer(t)
	oldEpoch := e.epoch(t)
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
			assert.Equal(t, oldEpoch, e.epoch(t), "校验失败不得递增纪元")
			var ct []byte
			require.NoError(t, e.st.DB.Raw(`SELECT secret_ciphertext FROM oidc_config`).Row().Scan(&ct))
			assert.Equal(t, oldCT, ct)
			assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "会话保持有效")
		})
	}
}

func TestUpdateOIDC_留空secret沿用旧值且仍可登录(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, _ := adminAndUser(t, e, admin)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)

	w := admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "本地会话不受影响")
	assert.Equal(t, http.StatusUnauthorized, user.get("/api/me").Code, "OIDC 会话失效")

	// 沿用的 secret 仍能换取令牌（先授权既有用户仍处于 active）。
	again := e.newBrowser(t)
	require.Equal(t, http.StatusFound, again.login("user-2").Code)
	assert.Equal(t, http.StatusOK, again.get("/probe/session").Code)
}
