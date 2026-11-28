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

// adminAndUser 返回已登录的本地管理员与已完成 OIDC 登录的已授权普通用户（含其用户 id）。
func adminAndUser(t *testing.T, e *sessEnv, admin *browser) (user *browser, userID int64) {
	t.Helper()
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-2").Header().Get("Location"))
	userID = e.userID(t, "user-2")
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", userID), "").Code)
	user = e.newBrowser(t)
	require.Equal(t, http.StatusFound, user.login("user-2").Code)
	return user, userID
}

func TestUsers_仅管理员可列出_且响应不含密钥或令牌(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, _ := adminAndUser(t, e, admin)

	w := user.get("/api/users")
	assert.Equal(t, http.StatusForbidden, w.Code, "普通用户不能列出用户")

	w = admin.get("/api/users")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	users := jsonBody(t, w)["users"].([]any)
	assert.Len(t, users, 2)

	for _, body := range []string{w.Body.String(), admin.get("/api/me").Body.String()} {
		assert.NotContains(t, body, e.idp.ClientSecret)
		assert.NotContains(t, body, admin.cookie(sessionCookie).Value)
		assert.NotContains(t, body, "$2a$", "不得含 bcrypt 哈希")
	}
}

func TestGrant_授权后可访问受保护接口(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-2").Header().Get("Location"))
	uid := e.userID(t, "user-2")

	w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "active", jsonBody(t, w)["user"].(map[string]any)["status"])

	// 授权后重新 OIDC 登录即可访问。
	user := e.newBrowser(t)
	require.Equal(t, http.StatusFound, user.login("user-2").Code)
	assert.Equal(t, http.StatusOK, user.get("/probe/session").Code)
	assert.Equal(t, http.StatusForbidden, user.get("/probe/admin").Code, "授权不等于管理员")
	assert.Equal(t, "admin_required", errorCode(t, user.get("/probe/admin")))

	assert.Equal(t, http.StatusNotFound, admin.api(http.MethodPost, "/api/users/99999/grant", "").Code)
	assert.Equal(t, http.StatusBadRequest, admin.api(http.MethodPost, "/api/users/abc/grant", "").Code)
}

func TestRevoke_撤销使其会话立即失效且无法重新登录(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, uid := adminAndUser(t, e, admin)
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

	// 已撤销的用户再次走完 IdP 登录也不创建会话：重定向到待授权页。
	again := e.newBrowser(t)
	w = again.login("user-2")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/pending", w.Header().Get("Location"))
	assert.Nil(t, again.cookie(sessionCookie))

	// 重新授权后恢复。
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	w = again.login("user-2")
	assert.Equal(t, "/", w.Header().Get("Location"))
	assert.Equal(t, http.StatusOK, again.get("/probe/session").Code)
}

func TestRevoke_不得撤销最后一名管理员(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	adminID := e.userID(t, "admin-1")

	w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "")
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "last_admin", errorCode(t, w))
	assert.Equal(t, http.StatusOK, admin.get("/probe/admin").Code, "被拒绝后管理员仍可用")

	t.Run("存在第二名管理员时可撤销其一，另一名不可再撤销", func(t *testing.T) {
		user, uid := adminAndUser(t, e, admin)
		require.NoError(t, e.st.DB.Exec(`UPDATE users SET is_admin = true WHERE id = ?`, uid).Error)

		w := admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, http.StatusUnauthorized, admin.get("/probe/admin").Code, "被撤销的管理员会话失效")

		w = user.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", uid), "")
		assert.Equal(t, "last_admin", errorCode(t, w))
	})
}

func TestRevoke_并发撤销两名管理员至少保留一名(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	user, uid := adminAndUser(t, e, admin)
	adminID := e.userID(t, "admin-1")
	require.NoError(t, e.st.DB.Exec(`UPDATE users SET is_admin = true WHERE id = ?`, uid).Error)

	codes := make(chan int, 2)
	go func() { codes <- admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", uid), "").Code }()
	go func() { codes <- user.api(http.MethodPost, fmt.Sprintf("/api/users/%d/revoke", adminID), "").Code }()
	a, b := <-codes, <-codes

	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin AND status = 'active'`),
		"并发互相撤销后必须恰好保留一名活跃管理员（返回码 %d、%d）", a, b)
}

func TestSession_空闲与绝对过期(t *testing.T) {
	t.Run("空闲超时失效", func(t *testing.T) {
		e, _ := newSessEnv(t, func(o *auth.Options) { o.SessionIdleTTL = 10 * time.Minute })
		b := e.newBrowser(t)
		require.Equal(t, http.StatusOK, b.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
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
		e, _ := newSessEnv(t, func(o *auth.Options) {
			o.SessionIdleTTL = 10 * time.Minute
			o.SessionAbsoluteTTL = 25 * time.Minute
		})
		b := e.newBrowser(t)
		require.Equal(t, http.StatusOK, b.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
		for i := 0; i < 2; i++ {
			e.clock.Advance(9 * time.Minute)
			require.Equal(t, http.StatusOK, b.get("/api/me").Code)
		}
		e.clock.Advance(9 * time.Minute) // 累计 27 分钟 > 25 分钟
		assert.Equal(t, http.StatusUnauthorized, b.get("/api/me").Code)
	})
}

func TestCSRF_违规的状态变更请求被拒(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-2").Header().Get("Location"))
	uid := e.userID(t, "user-2")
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
		assert.Equal(t, "csrf_rejected", errorCode(t, admin.raw(http.MethodPost, "/api/auth/login", "{}", nil)))
		assert.Equal(t, "csrf_rejected", errorCode(t, admin.raw(http.MethodPost, "/api/init/register", "{}", nil)))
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

func TestCallback_非active时auth路径409(t *testing.T) {
	e := newRawSessEnv(t, nil)
	for _, path := range []string{"/auth/login", "/auth/callback?code=x&state=y", "/auth/anything/else", "/auth"} {
		w := e.newBrowser(t).get(path)
		assert.Equal(t, http.StatusConflict, w.Code, path)
		assert.Equal(t, "oidc_not_active", errorCode(t, w))
	}
}

func TestLogin_OIDC登录重定向到首页或待授权页(t *testing.T) {
	e, admin := newSessEnv(t, nil)
	// 已授权用户：回首页。
	pending := e.newBrowser(t)
	require.Equal(t, "/pending", pending.login("user-1").Header().Get("Location"))
	grantSubject(t, admin, "user-1")
	b := e.newBrowser(t)
	w := b.login("user-1")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))

	// 回调校验失败：可理解的 400 错误（JSON，浏览器整页跳转场景下可读）。
	attacker := e.newBrowser(t)
	aw := attacker.get("/auth/login")
	require.Equal(t, http.StatusFound, aw.Code)
	u, _ := url.Parse(aw.Header().Get("Location"))
	q := u.Query()
	q.Set("login_hint", "x")
	u.RawQuery = q.Encode()
	cb := e.idp.Login(t, u.String())
	victim := e.newBrowser(t)
	w = victim.get("/auth/callback?" + url.Values{"code": {cb.Get("code")}, "state": {cb.Get("state")}}.Encode())
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
