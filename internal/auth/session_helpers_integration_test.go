//go:build integration

package auth_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/auth/fakeidp"
	"github.com/EquentR/delens/internal/store/storetest"
)

// 登录会话相关集成测试的公共夹具：假 IdP + 真实 PG + Gin 引擎 + 模拟浏览器。

const (
	sessionCookie = "delens_session"
	loginCookie   = "delens_login"
	csrfHeader    = "X-DeLens-CSRF"
)

// realClock 是锚定在真实当前时间的可推进时钟。假 IdP 用真实时间签发 ID Token，
// 因此不能沿用起点固定在过去/未来的 fakeClock。
type realClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *realClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *realClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// sessEnv 是已挂载路由的测试环境。
type sessEnv struct {
	*testEnv
	clock *realClock
	h     http.Handler
}

// newSessEnv 创建本地管理员已注册、OIDC 已配置激活的环境，
// 并返回已登录管理员的浏览器（auth_source='local'）。
func newSessEnv(t *testing.T, mod func(*auth.Options)) (*sessEnv, *browser) {
	t.Helper()
	e := newRawSessEnv(t, mod)
	b := e.newBrowser(t)
	require.Equal(t, http.StatusCreated, b.api(http.MethodPost, "/api/init/register", registerBody("admin-1", testPassword)).Code)
	require.Equal(t, http.StatusOK, b.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)
	return e, b
}

// activateOIDC 在未配置的环境中直接完成 OIDC 配置（使用管理员会话）。
func (e *sessEnv) activateOIDC(t *testing.T, admin *browser) {
	t.Helper()
	require.Equal(t, http.StatusOK, admin.api(http.MethodPut, "/api/oidc", oidcBody(t, e.idp, e.idp.ClientSecret)).Code)
}

// newRawSessEnv 创建未注册任何用户、OIDC 未配置的环境，已挂载路由。
func newRawSessEnv(t *testing.T, mod func(*auth.Options)) *sessEnv {
	t.Helper()
	clock := &realClock{}
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, func(o *auth.Options) {
		o.Now = clock.Now
		if mod != nil {
			mod(o)
		}
	})
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	idp := fakeidp.New(t)
	idp.Now = clock.Now
	e := &testEnv{svc: svc, st: st, idp: idp, logs: logs}
	r := gin.New()
	svc.Mount(r)
	// 探针路由：代表后续任务挂载的受保护接口。
	r.GET("/probe/session", svc.RequireSession(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/probe/admin", svc.RequireAdmin(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	return &sessEnv{testEnv: e, clock: clock, h: r}
}

// browser 模拟一个浏览器：保存 Cookie，按 Path 回送；Secure Cookie 在 httptest 下也回送。
type browser struct {
	t       *testing.T
	e       *sessEnv
	cookies map[string]*http.Cookie
}

func (e *sessEnv) newBrowser(t *testing.T) *browser {
	return &browser{t: t, e: e, cookies: map[string]*http.Cookie{}}
}

func (b *browser) send(req *http.Request) *httptest.ResponseRecorder {
	for _, c := range b.cookies {
		if strings.HasPrefix(req.URL.Path, c.Path) {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	w := httptest.NewRecorder()
	b.e.h.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
			continue
		}
		b.cookies[c.Name] = c
	}
	return w
}

// get 发送不带任何自定义头的 GET。
func (b *browser) get(target string) *httptest.ResponseRecorder {
	return b.send(httptest.NewRequest(http.MethodGet, target, nil))
}

// raw 发送请求，只带调用方指定的头（用于构造 CSRF 违规）。
func (b *browser) raw(method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return b.send(req)
}

// api 发送满足 CSRF 要求（JSON 内容类型 + 自定义头）的状态变更请求。
func (b *browser) api(method, target, body string) *httptest.ResponseRecorder {
	return b.raw(method, target, body, map[string]string{
		"Content-Type": "application/json",
		csrfHeader:     "1",
	})
}

// cookie 返回浏览器当前保存的 Cookie（没有则为 nil）。
func (b *browser) cookie(name string) *http.Cookie { return b.cookies[name] }

// login 走完整 OIDC 登录：GET /auth/login → 假 IdP（login_hint 指定身份）→ GET /auth/callback。
func (b *browser) login(subject string) *httptest.ResponseRecorder {
	b.t.Helper()
	w := b.get("/auth/login")
	require.Equal(b.t, http.StatusFound, w.Code)
	return b.finishLogin(w, subject)
}

// reauth 走重新认证流程（GET /auth/login?reauth=1）。
func (b *browser) reauth(subject string) *httptest.ResponseRecorder {
	b.t.Helper()
	w := b.get("/auth/login?reauth=1")
	require.Equal(b.t, http.StatusFound, w.Code)
	return b.finishLogin(w, subject)
}

func (b *browser) finishLogin(redirect *httptest.ResponseRecorder, subject string) *httptest.ResponseRecorder {
	b.t.Helper()
	u, err := url.Parse(redirect.Header().Get("Location"))
	require.NoError(b.t, err)
	q := u.Query()
	q.Set("login_hint", subject)
	u.RawQuery = q.Encode()
	cb := b.e.idp.Login(b.t, u.String())
	return b.get("/auth/callback?" + url.Values{"code": {cb.Get("code")}, "state": {cb.Get("state")}}.Encode())
}

// userID 返回数据库中 subject 对应的用户 id。
func (e *sessEnv) userID(t *testing.T, subject string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, e.st.DB.Raw(`SELECT id FROM users WHERE subject = ?`, subject).Row().Scan(&id))
	return id
}

// count 执行 SELECT count(*) 查询。
func (e *sessEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, e.st.DB.Raw(query, args...).Row().Scan(&n))
	return n
}
