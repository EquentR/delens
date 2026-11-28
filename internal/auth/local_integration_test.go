//go:build integration

package auth_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/auth/fakeidp"
	"github.com/EquentR/delens/internal/store/storetest"
)

// localEnv 是未注册任何用户、已挂载路由的环境。
func newLocalEnv(t *testing.T) *sessEnv {
	t.Helper()
	return newRawSessEnv(t, nil)
}

func registerBody(username, password string) string {
	return fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)
}

func loginBody(username, password string) string {
	return fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)
}

const testPassword = "correct-horse-9f3a"

func TestRegister_空库注册成为首个管理员(t *testing.T) {
	e := newLocalEnv(t)
	b := e.newBrowser(t)

	// 注册前：status 报告无用户。
	w := b.get("/api/init/status")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, jsonBody(t, w)["has_users"])

	w = b.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	u := jsonBody(t, w)["user"].(map[string]any)
	assert.Equal(t, true, u["is_admin"])
	assert.Equal(t, "active", u["status"])
	assert.Equal(t, "admin-1", u["username"])
	assert.NotContains(t, w.Body.String(), testPassword)
	assert.NotContains(t, w.Body.String(), "password_hash")

	// 库中是 bcrypt 哈希而非明文。
	var hash string
	require.NoError(t, e.st.DB.Raw(`SELECT password_hash FROM users WHERE username = 'admin-1'`).Row().Scan(&hash))
	assert.NotEmpty(t, hash)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(testPassword)))
	var issuer, subject string
	require.NoError(t, e.st.DB.Raw(`SELECT issuer, subject FROM users WHERE username = 'admin-1'`).Row().Scan(&issuer, &subject))
	assert.Equal(t, "local", issuer)
	assert.Equal(t, "admin-1", subject)

	// 注册后：status 报告有用户，注册入口关闭。
	w = b.get("/api/init/status")
	assert.Equal(t, true, jsonBody(t, w)["has_users"])
	w = b.api(http.MethodPost, "/api/init/register", registerBody("second-admin", testPassword))
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users`))
}

func TestRegister_输入校验(t *testing.T) {
	e := newLocalEnv(t)
	b := e.newBrowser(t)
	tests := []struct {
		name     string
		username string
		password string
	}{
		{"用户名太短", "ab", testPassword},
		{"用户名含非法字符", "ad min", testPassword},
		{"密码太短", "admin-1", "short"},
		{"密码超过 72 字节", "admin-1", strings.Repeat("a", 73)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := b.api(http.MethodPost, "/api/init/register", registerBody(tt.username, tt.password))
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, "invalid_config", errorCode(t, w))
			assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM users`))
		})
	}
}

func TestRegister_并发注册只有一个成功(t *testing.T) {
	e := newLocalEnv(t)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			b := e.newBrowser(t)
			codes[i] = b.api(http.MethodPost, "/api/init/register", registerBody(fmt.Sprintf("admin-%d", i), testPassword)).Code
		}(i)
	}
	close(start)
	wg.Wait()

	var created, closed int
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusNotFound:
			closed++
		default:
			t.Fatalf("出现非预期状态码：%d", c)
		}
	}
	assert.Equal(t, 1, created, "并发注册只能有一个成功")
	assert.Equal(t, n-1, closed)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin`))
}

func TestLogin_成功失败与统一401(t *testing.T) {
	e := newLocalEnv(t)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, admin.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)

	// 登录失败：用户不存在与密码错误返回同样的 401，不可区分。
	for name, body := range map[string]string{
		"密码错误":  loginBody("admin-1", "wrong-password-9"),
		"用户不存在": loginBody("nobody", testPassword),
	} {
		w := e.newBrowser(t).api(http.MethodPost, "/api/auth/login", body)
		assert.Equal(t, http.StatusUnauthorized, w.Code, name)
		assert.Equal(t, "invalid_credentials", errorCode(t, w), name)
		assert.Nil(t, e.newBrowser(t).cookie(sessionCookie))
	}

	// 登录成功：签发会话 Cookie，可访问受保护接口。
	b := e.newBrowser(t)
	w := b.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), testPassword)
	c := b.cookie(sessionCookie)
	require.NotNil(t, c)
	assert.True(t, c.HttpOnly && c.Secure)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
	// 登录成功签发了会话（注册即登录已有一个，再次登录新增一个）。
	assert.GreaterOrEqual(t, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'local'`), 1)

	u := meUser(t, b.get("/api/me"))
	assert.Equal(t, "admin-1", u["username"])
	assert.Equal(t, true, u["is_admin"])
	assert.Equal(t, http.StatusOK, b.get("/probe/admin").Code)

	// 响应体不含密码哈希。
	assert.NotContains(t, w.Body.String(), "$2a$")
	assert.NotContains(t, b.get("/api/me").Body.String(), "$2a$")
}

func TestLogin_本地登录受CSRF保护(t *testing.T) {
	e := newLocalEnv(t)
	b := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, b.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)

	w := b.raw(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword), map[string]string{"Content-Type": "application/json"})
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "csrf_rejected", errorCode(t, w))
	// CSRF 拒绝不得新增会话（注册即登录产生的会话不计）。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions`))
}

func TestResetPassword_重置后旧会话失效新密码可登录(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)

	user := e.newBrowser(t)
	require.Equal(t, http.StatusOK, user.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
	require.Equal(t, http.StatusOK, user.get("/api/me").Code)
	uid := e.userID(t, "admin-1")

	// 非管理员不能重置（此处只有一个管理员，用未登录请求验证边界）。
	assert.Equal(t, http.StatusUnauthorized, e.newBrowser(t).api(http.MethodPost, fmt.Sprintf("/api/users/%d/reset-password", uid), `{"password":"new-password-123"}`).Code)

	// 管理员重置密码。
	w := user.api(http.MethodPost, fmt.Sprintf("/api/users/%d/reset-password", uid), `{"password":"new-password-123"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 该用户全部会话失效（包括执行操作的管理员自己的会话，因为重置的是自己）。
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?`, uid))
	assert.Equal(t, http.StatusUnauthorized, user.get("/api/me").Code)

	// 旧密码不能再登录，新密码可以。
	assert.Equal(t, http.StatusUnauthorized, e.newBrowser(t).api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
	again := e.newBrowser(t)
	assert.Equal(t, http.StatusOK, again.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", "new-password-123")).Code)

	// 短密码被拒绝。
	assert.Equal(t, http.StatusBadRequest, again.api(http.MethodPost, fmt.Sprintf("/api/users/%d/reset-password", uid), `{"password":"short"}`).Code)
	// 不存在的用户 404。
	assert.Equal(t, http.StatusNotFound, again.api(http.MethodPost, `/api/users/99999/reset-password`, `{"password":"new-password-123"}`).Code)
}

func TestResetPassword_其他用户的会话也被失效(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)

	// 造一个普通 active 用户并登录出两处会话。
	require.NoError(t, e.st.DB.Exec(`INSERT INTO users (issuer, subject, username, password_hash, is_admin, status)
		VALUES ('local', 'user-2', 'user-2', '', false, 'active')`).Error)
	uid := e.userID(t, "user-2")
	require.NoError(t, e.st.DB.Exec(`UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE username = 'admin-1') WHERE id = ?`, uid).Error)
	u1 := e.newBrowser(t)
	require.Equal(t, http.StatusOK, u1.api(http.MethodPost, "/api/auth/login", loginBody("user-2", testPassword)).Code)

	adminID := e.userID(t, "admin-1")
	before := e.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?`, adminID)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/reset-password", uid), `{"password":"brand-new-pw-9"}`).Code)

	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?`, uid), "被重置用户的会话全部失效")
	assert.Equal(t, before, e.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?`, adminID), "管理员的会话不受影响")
}

func TestMigration_旧库OIDC用户数据保留(t *testing.T) {
	// 模拟旧库升级：users 行只有 issuer/subject，无 username/password_hash。
	e := newLocalEnv(t)
	require.NoError(t, e.st.DB.Exec(`INSERT INTO users (issuer, subject, email, display_name, is_admin, status, last_login_at)
		VALUES ('https://idp.example.com', 'sub-1', 'a@example.com', '旧用户', true, 'active', now())`).Error)

	var username *string
	var hash *string
	require.NoError(t, e.st.DB.Raw(`SELECT username, password_hash FROM users WHERE subject = 'sub-1'`).Row().Scan(&username, &hash))
	assert.Nil(t, username, "旧行的 username 保持 NULL，不强行回填")
	assert.Nil(t, hash)

	// 迁移后该用户不影响"是否已有用户"的判定：已有用户则注册入口关闭。
	has, err := e.svc.HasUsers(ctxT(t))
	require.NoError(t, err)
	assert.True(t, has, "升级库已有 OIDC 用户：公开注册入口保持关闭，须由管理员经运维操作设置本地凭证")
}

func TestMigration_sessions默认认证来源为oidc(t *testing.T) {
	e := newLocalEnv(t)
	require.NoError(t, e.st.DB.Exec(`INSERT INTO users (issuer, subject, is_admin, status) VALUES ('https://idp.example.com', 'sub-1', false, 'active')`).Error)
	require.NoError(t, e.st.DB.Exec(`INSERT INTO sessions (token_hash, user_id, config_epoch, expires_at)
		VALUES (decode('aa', 'hex'), 1, 0, now() + interval '1 hour')`).Error)
	var src string
	require.NoError(t, e.st.DB.Raw(`SELECT auth_source FROM sessions`).Row().Scan(&src))
	assert.Equal(t, "oidc", src, "旧会话默认视为 OIDC 会话，配置变更时随之失效")
}

func TestUpdateOIDC_只使OIDC会话失效本地会话存活(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	local := e.newBrowser(t)
	require.Equal(t, http.StatusOK, local.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)

	// 管理员（本地会话）配置 OIDC。
	body := oidcBody(t, e.idp, e.idp.ClientSecret)
	w := local.api(http.MethodPut, "/api/oidc", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "active", jsonBody(t, w)["state"])
	assert.Equal(t, http.StatusOK, local.get("/api/me").Code, "配置变更后本地会话保持有效")

	// OIDC 登录一个已授权的 active 用户，产生 OIDC 会话。
	require.NoError(t, e.st.DB.Exec(`INSERT INTO users (issuer, subject, username, is_admin, status)
		VALUES (?, 'oidc-sub', 'oidc-user', false, 'active')`, e.idp.Issuer()).Error)
	oidcUser := e.newBrowser(t)
	require.Equal(t, http.StatusFound, oidcUser.login("oidc-sub").Code)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'oidc'`))

	// 再次变更 OIDC 配置：OIDC 会话失效，本地会话存活。
	e.idp.Set(func(b *fakeidp.Behavior) {})
	idp2 := fakeidp.New(t)
	w = local.api(http.MethodPut, "/api/oidc", oidcBody(t, idp2, idp2.ClientSecret))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM sessions WHERE auth_source = 'oidc'`), "OIDC 会话全部失效")
	assert.Equal(t, http.StatusOK, local.get("/api/me").Code, "本地会话不受影响")
	assert.Equal(t, http.StatusUnauthorized, oidcUser.get("/api/me").Code)
}

func TestUpdateOIDC_校验失败保留旧配置且无需重新认证(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)

	// 本地会话没有 auth_time 也能直接变更配置（不再要求近期重新认证）。
	bad := fakeidp.New(t)
	bad.Set(func(b *fakeidp.Behavior) { b.DiscoveryIssuer = "https://evil.example.com" })
	w := admin.api(http.MethodPut, "/api/oidc", oidcBody(t, bad, "s3cret-value"))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "s3cret-value")
	assert.Equal(t, "unconfigured", string(e.mustState(t)), "校验失败保持 unconfigured")

	// 合法配置直接激活。
	w = admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, auth.StateActive, e.mustState(t))
	assert.Equal(t, http.StatusOK, admin.get("/api/me").Code)
}

func TestClearOIDC_清除后回到unconfigured且登录入口409(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)

	// 清除前 OIDC 登录可用（重定向到 IdP）。
	assert.Equal(t, http.StatusFound, e.newBrowser(t).get("/auth/login").Code)

	w := admin.api(http.MethodDelete, "/api/oidc", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "unconfigured", jsonBody(t, w)["state"])

	// 清除后登录入口 409，脱敏元数据为空。
	assert.Equal(t, http.StatusConflict, e.newBrowser(t).get("/auth/login").Code)
	w = admin.get("/api/oidc")
	require.Equal(t, http.StatusOK, w.Code)
	info := jsonBody(t, w)["oidc"].(map[string]any)
	assert.Equal(t, "unconfigured", info["state"])
	assert.Equal(t, false, info["has_secret"])
	assert.Equal(t, "", info["issuer"])

	// 重新配置无需旧的 secret（首次配置语义）。
	idp2 := fakeidp.New(t)
	assert.Equal(t, http.StatusBadRequest, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, idp2, "")).Code, "清除后视为首次配置，必须提供 secret")
	assert.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, idp2, idp2.ClientSecret)).Code)
}

func TestOIDC首登自动创建pending用户且不签发会话(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)

	// 首次 OIDC 登录：自动创建 pending 用户，重定向到待授权页，不签发会话。
	newcomer := e.newBrowser(t)
	w := newcomer.login("new-subject")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/pending", w.Header().Get("Location"))
	assert.Nil(t, newcomer.cookie(sessionCookie))

	u := struct {
		Status, Username, Email string
		IsAdmin                 bool
	}{}
	require.NoError(t, e.st.DB.Raw(`SELECT status, username, email, is_admin FROM users WHERE subject = 'new-subject'`).
		Row().Scan(&u.Status, &u.Username, &u.Email, &u.IsAdmin))
	assert.Equal(t, "pending", u.Status)
	assert.Equal(t, false, u.IsAdmin, "OIDC 用户一律不自动成为管理员")
	assert.Equal(t, "new-subject", u.Username, "username 从 email 本地部分派生")
	assert.Equal(t, "new-subject@example.com", u.Email)

	// 管理员授权后，再次 OIDC 登录签发会话并进入首页。
	uid := e.userID(t, "new-subject")
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, fmt.Sprintf("/api/users/%d/grant", uid), "").Code)
	w = newcomer.login("new-subject")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
	require.NotNil(t, newcomer.cookie(sessionCookie))
	assert.Equal(t, http.StatusOK, newcomer.get("/probe/session").Code)

	// 换 issuer 后原 OIDC 用户不自动提权：新 issuer 下的首个登录者同样是 pending。
	idp2 := fakeidp.New(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, idp2, idp2.ClientSecret)).Code)
	e.idp = idp2
	stranger := e.newBrowser(t)
	w = stranger.login("stranger-sub")
	assert.Equal(t, "/pending", w.Header().Get("Location"))
	assert.Nil(t, stranger.cookie(sessionCookie))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE is_admin`), "仍只有本地注册的管理员")
}

func TestOIDC用户名派生冲突时追加后缀(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("alice", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("alice", testPassword)).Code)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)

	// OIDC 用户派生出的用户名 "alice" 与本地管理员冲突：自动追加短后缀。
	// login_hint 会把 email 覆盖为 "<hint>@example.com"，因此用 Claims 强制 email 为 alice。
	e.idp.Set(func(b *fakeidp.Behavior) { b.Claims = map[string]any{"email": "alice@example.com"} })
	newcomer := e.newBrowser(t)
	require.Equal(t, "/pending", newcomer.login("oidc-sub").Header().Get("Location"))
	var username string
	require.NoError(t, e.st.DB.Raw(`SELECT username FROM users WHERE subject = 'oidc-sub'`).Row().Scan(&username))
	assert.True(t, strings.HasPrefix(username, "alice-"), "冲突时追加短后缀：%q", username)
	assert.Len(t, username, len("alice-")+4)
}

func TestOIDC非active时登录入口409(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	// 未配置 OIDC：登录入口 409；本地登录不受影响。
	w := e.newBrowser(t).get("/auth/login")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "oidc_not_active", errorCode(t, w))
	assert.Equal(t, http.StatusOK, e.newBrowser(t).api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
}

func TestGetOIDC_脱敏元数据不含secret且仅管理员可读(t *testing.T) {
	e := newLocalEnv(t)
	reg := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, reg.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	admin := e.newBrowser(t)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPost, "/api/auth/login", loginBody("admin-1", testPassword)).Code)
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)

	assert.Equal(t, http.StatusUnauthorized, e.newBrowser(t).get("/api/oidc").Code)

	w := admin.get("/api/oidc")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), e.idp.ClientSecret)
	info := jsonBody(t, w)["oidc"].(map[string]any)
	assert.Equal(t, "active", info["state"])
	assert.Equal(t, e.idp.Issuer(), info["issuer"])
	assert.Equal(t, true, info["has_secret"])
	assert.NotContains(t, w.Body.String(), "ciphertext")
}

func TestStore_迁移到00008后状态为unconfigured(t *testing.T) {
	_ = storetest.NewMigratedStore(t) // 迁移成功即为本用例主体；下面用另一个库检查状态取值
	e := newLocalEnv(t)
	assert.Equal(t, auth.StateUnconfigured, e.mustState(t), "旧语义 uninitialized 已更名为 unconfigured")
}
