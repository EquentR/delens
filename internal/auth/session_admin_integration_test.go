//go:build integration

package auth_test

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
)

// adminAndUser 返回已登录的管理员与处于 pending 的普通用户（含其用户 id）。
func adminAndUser(t *testing.T, e *sessEnv) (admin, user *browser, userID int64) {
	t.Helper()
	admin = e.newBrowser(t)
	require.Equal(t, http.StatusFound, admin.login("admin-1").Code)
	user = e.newBrowser(t)
	require.Equal(t, http.StatusFound, user.login("user-2").Code)
	return admin, user, e.userID(t, "user-2")
}

func TestUsers_仅管理员可列出_且响应不含密钥或令牌(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, _ := adminAndUser(t, e)

	w := user.get("/api/users")
	assert.Equal(t, http.StatusForbidden, w.Code, "pending 用户不能列出用户")

	w = admin.get("/api/users")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	users := jsonBody(t, w)["users"].([]any)
	assert.Len(t, users, 2)

	for _, body := range []string{w.Body.String(), admin.get("/api/me").Body.String()} {
		assert.NotContains(t, body, e.idp.ClientSecret)
		assert.NotContains(t, body, admin.cookie(sessionCookie).Value)
		assert.NotContains(t, body, "token")
		assert.NotContains(t, body, "secret")
	}
}

func TestGrant_授权后可访问受保护接口(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	require.Equal(t, http.StatusForbidden, user.get("/probe/session").Code)

	w := user.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "")
	assert.Equal(t, http.StatusForbidden, w.Code, "普通用户不能授权")

	w = admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "active", jsonBody(t, w)["user"].(map[string]any)["status"])

	assert.Equal(t, http.StatusOK, user.get("/probe/session").Code, "授权后无需重新登录即可访问")
	assert.Equal(t, http.StatusForbidden, user.get("/probe/admin").Code, "授权不等于管理员")
	assert.Equal(t, "admin_required", errorCode(t, user.get("/probe/admin")))

	assert.Equal(t, http.StatusNotFound, admin.api(http.MethodPost, "/api/users/99999/grant", "").Code)
	assert.Equal(t, http.StatusBadRequest, admin.api(http.MethodPost, "/api/users/abc/grant", "").Code)
}

func TestRevoke_撤销使其会话立即失效且无法重新登录(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	// 该用户有两处会话（两个浏览器）。
	user2 := e.newBrowser(t)
	require.Equal(t, http.StatusFound, user2.login("user-2").Code)
	require.Equal(t, http.StatusOK, user.get("/probe/session").Code)
	require.Equal(t, http.StatusOK, user2.get("/probe/session").Code)

	w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", uid), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "revoked", jsonBody(t, w)["user"].(map[string]any)["status"])

	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?`, uid), "撤销在同一事务内删除其全部会话")
	for _, b := range []*browser{user, user2} {
		assert.Equal(t, http.StatusUnauthorized, b.get("/probe/session").Code, "撤销后会话立即失效")
		assert.Equal(t, http.StatusUnauthorized, b.get("/api/me").Code)
	}

	// 已撤销的用户再次走完 IdP 登录也不创建会话。
	again := e.newBrowser(t)
	w = again.login("user-2")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "account_revoked", errorCode(t, w))
	assert.Nil(t, again.cookie(sessionCookie))

	// 重新授权后恢复。
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	assert.Equal(t, http.StatusFound, again.login("user-2").Code)
	assert.Equal(t, http.StatusOK, again.get("/probe/session").Code)
}

func TestRevoke_不得撤销最后一名管理员(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, _, _ := adminAndUser(t, e)
	adminID := e.userID(t, "admin-1")

	w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "")
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "last_admin", errorCode(t, w))
	assert.Equal(t, http.StatusOK, admin.get("/probe/admin").Code, "被拒绝后管理员仍可用")

	t.Run("存在第二名管理员时可撤销其一，另一名不可再撤销", func(t *testing.T) {
		secondID := e.userID(t, "user-2")
		require.NoError(t, e.st.DB.Exec(`UPDATE users SET is_admin = true, status = 'active' WHERE id = ?`, secondID).Error)

		w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, http.StatusUnauthorized, admin.get("/probe/admin").Code, "被撤销的管理员会话失效")

		second := e.newBrowser(t)
		require.Equal(t, http.StatusFound, second.login("user-2").Code)
		w = second.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", secondID), "")
		assert.Equal(t, "last_admin", errorCode(t, w))
	})
}

func TestRevoke_并发撤销两名管理员至少保留一名(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, user, uid := adminAndUser(t, e)
	adminID := e.userID(t, "admin-1")
	require.NoError(t, e.st.DB.Exec(`UPDATE users SET is_admin = true, status = 'active' WHERE id = ?`, uid).Error)

	codes := make(chan int, 2)
	go func() { codes <- admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", uid), "").Code }()
	go func() { codes <- user.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "").Code }()
	a, b := <-codes, <-codes

	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin AND status = 'active'`),
		"并发互相撤销后必须恰好保留一名活跃管理员（返回码 %d、%d）", a, b)
}

func TestSession_空闲与绝对过期(t *testing.T) {
	t.Run("空闲超时失效", func(t *testing.T) {
		e := newSessEnv(t, func(o *auth.Options) { o.SessionIdleTTL = 10 * time.Minute })
		b := e.newBrowser(t)
		require.Equal(t, http.StatusFound, b.login("admin-1").Code)
		e.clock.Advance(9 * time.Minute)
		assert.Equal(t, http.StatusOK, b.get("/api/me").Code)
		e.clock.Advance(9 * time.Minute) // 距上次访问 9 分钟：空闲期被滑动延长
		assert.Equal(t, http.StatusOK, b.get("/api/me").Code)
		e.clock.Advance(11 * time.Minute) // 距上次访问 11 分钟
		w := b.get("/api/me")
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, "unauthenticated", errorCode(t, w))
		assert.Nil(t, b.cookie(sessionCookie), "失效时清除 Cookie")
	})

	t.Run("绝对过期即使持续活动也失效", func(t *testing.T) {
		e := newSessEnv(t, func(o *auth.Options) {
			o.SessionIdleTTL = 10 * time.Minute
			o.SessionAbsoluteTTL = 25 * time.Minute
		})
		b := e.newBrowser(t)
		require.Equal(t, http.StatusFound, b.login("admin-1").Code)
		for i := 0; i < 2; i++ {
			e.clock.Advance(9 * time.Minute)
			require.Equal(t, http.StatusOK, b.get("/api/me").Code)
		}
		e.clock.Advance(9 * time.Minute) // 累计 27 分钟 > 25 分钟
		assert.Equal(t, http.StatusUnauthorized, b.get("/api/me").Code)
	})
}

func TestLogout_销毁会话(t *testing.T) {
	e := newSessEnv(t, nil)
	b := e.newBrowser(t)
	require.Equal(t, http.StatusFound, b.login("admin-1").Code)
	token := b.cookie(sessionCookie).Value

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

func TestCSRF_违规的状态变更请求被拒(t *testing.T) {
	e := newSessEnv(t, nil)
	admin, _, uid := adminAndUser(t, e)
	target := fmt.Sprintf("/api/users/%d/grant", uid)

	tests := []struct {
		name string
		hdr  map[string]string
	}{
		{"缺少自定义头", map[string]string{"Content-Type": "application/json"}},
		{"自定义头取值错误", map[string]string{"Content-Type": "application/json", csrfHeader: "0"}},
		{"缺少 JSON 内容类型", map[string]string{csrfHeader: "1"}},
		{"表单内容类型", map[string]string{"Content-Type": "application/x-www-form-urlencoded", csrfHeader: "1"}},
		{"text/plain 简单请求", map[string]string{"Content-Type": "text/plain", csrfHeader: "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := admin.raw(http.MethodPost, target, "", tt.hdr)
			assert.Equal(t, http.StatusForbidden, w.Code)
			assert.Equal(t, "csrf_rejected", errorCode(t, w))
			assert.Equal(t, "pending", e.statusOf(t, uid), "违规请求不得产生任何副作用")
		})
	}

	t.Run("登出与配置变更同样受保护", func(t *testing.T) {
		assert.Equal(t, "csrf_rejected", errorCode(t, admin.raw(http.MethodPost, "/auth/logout", "", nil)))
		assert.Equal(t, "csrf_rejected", errorCode(t, admin.raw(http.MethodPut, "/api/oidc", "{}", nil)))
		assert.Equal(t, http.StatusOK, admin.get("/api/me").Code, "违规登出不得销毁会话")
	})

	t.Run("带 charset 的 JSON 内容类型合法", func(t *testing.T) {
		w := admin.raw(http.MethodPost, target, "", map[string]string{"Content-Type": "application/json; charset=utf-8", csrfHeader: "1"})
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

func (e *sessEnv) statusOf(t *testing.T, id int64) string {
	t.Helper()
	var s string
	require.NoError(t, e.st.DB.Raw(`SELECT status FROM users WHERE id = ?`, id).Row().Scan(&s))
	return s
}

func TestCallback_浏览器绑定在HTTP层生效(t *testing.T) {
	e := newSessEnv(t, nil)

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
		assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions`))
	})

	t.Run("提供方返回错误时不创建会话", func(t *testing.T) {
		b := e.newBrowser(t)
		w := b.get("/auth/callback?error=access_denied&error_description=SECRET-TEXT")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.NotContains(t, w.Body.String(), "SECRET-TEXT")
	})
}
