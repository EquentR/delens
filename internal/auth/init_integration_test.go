//go:build integration

package auth_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/auth/fakeidp"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// testEnv 聚合一个服务实例所需的全部测试依赖。
type testEnv struct {
	svc   *auth.InitService
	st    *store.Store
	idp   *fakeidp.Server
	logs  *observer.ObservedLogs
	token string // Bootstrap 打印的初始化令牌
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// newService 在给定 Store 上创建服务（不执行 Bootstrap）。
func newService(t *testing.T, st *store.Store, key byte, mod func(*auth.Options)) (*auth.InitService, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	c, err := auth.NewCrypto(testKey(key))
	require.NoError(t, err)
	opts := auth.Options{
		Store:                 st,
		Crypto:                c,
		Logger:                zap.New(core),
		AllowInsecureLoopback: true,
	}
	if mod != nil {
		mod(&opts)
	}
	svc, err := auth.NewInitService(opts)
	require.NoError(t, err)
	return svc, logs
}

// issuedTokens 从日志中取出所有打印过的初始化令牌。
func issuedTokens(logs *observer.ObservedLogs) []string {
	var out []string
	for _, e := range logs.All() {
		if v, ok := e.ContextMap()["init_token"].(string); ok {
			out = append(out, v)
		}
	}
	return out
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, nil)
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	toks := issuedTokens(logs)
	require.Len(t, toks, 1, "启动时应打印且只打印一次初始化令牌")
	return &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs, token: toks[0]}
}

func TestBootstrap_未初始化时签发令牌并只存哈希(t *testing.T) {
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, nil)

	state, err := svc.Status(ctxT(t))
	require.NoError(t, err)
	require.Equal(t, auth.StateUninitialized, state)

	require.NoError(t, svc.Bootstrap(ctxT(t)))

	toks := issuedTokens(logs)
	require.Len(t, toks, 1)
	var hash []byte
	require.NoError(t, st.DB.Raw(`SELECT init_token_hash FROM oidc_config`).Row().Scan(&hash))
	require.NotEmpty(t, hash)
	require.True(t, auth.MatchInitToken(toks[0], hash), "库中哈希应对应日志中的令牌")
	require.NotContains(t, string(hash), toks[0])
}

const testRedirectURI = "http://127.0.0.1:18080/auth/callback"

// req 返回一份对本环境假 IdP 有效的初始化请求。
func (e *testEnv) req() auth.InitRequest {
	return auth.InitRequest{
		Token:        e.token,
		Issuer:       e.idp.Issuer(),
		ClientID:     e.idp.ClientID,
		ClientSecret: e.idp.ClientSecret,
		RedirectURI:  testRedirectURI,
	}
}

func (e *testEnv) mustState(t *testing.T) auth.State {
	t.Helper()
	s, err := e.svc.Status(ctxT(t))
	require.NoError(t, err)
	return s
}

func TestSubmit_错误令牌被拒绝且不写入配置(t *testing.T) {
	e := newEnv(t)
	req := e.req()
	req.Token = "wrong-token"

	err := e.svc.Submit(ctxT(t), req)
	require.ErrorIs(t, err, auth.ErrInvalidToken)
	require.Equal(t, auth.StateUninitialized, e.mustState(t))

	var issuer string
	require.NoError(t, e.st.DB.Raw(`SELECT issuer FROM oidc_config`).Row().Scan(&issuer))
	require.Empty(t, issuer)
}

func TestSubmit_正确令牌写入加密配置并进入未验证状态(t *testing.T) {
	e := newEnv(t)
	req := e.req()
	req.TenantConstraint = "email_domain=example.com"

	require.NoError(t, e.svc.Submit(ctxT(t), req))
	require.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))

	var row struct {
		Issuer, ClientID, RedirectURI, TenantConstraint string
		SecretCiphertext                                []byte
		KeyVersion                                      int
	}
	require.NoError(t, e.st.DB.Raw(`SELECT issuer, client_id, redirect_uri, tenant_constraint, secret_ciphertext, key_version FROM oidc_config`).
		Row().Scan(&row.Issuer, &row.ClientID, &row.RedirectURI, &row.TenantConstraint, &row.SecretCiphertext, &row.KeyVersion))
	require.Equal(t, e.idp.Issuer(), row.Issuer)
	require.Equal(t, e.idp.ClientID, row.ClientID)
	require.Equal(t, testRedirectURI, row.RedirectURI)
	require.Equal(t, "email_domain=example.com", row.TenantConstraint)
	require.Equal(t, auth.CurrentKeyVersion, row.KeyVersion)

	require.NotContains(t, string(row.SecretCiphertext), e.idp.ClientSecret, "secret 不得以明文落库")
	c, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)
	pt, err := c.Decrypt("singleton", row.KeyVersion, row.SecretCiphertext)
	require.NoError(t, err)
	require.Equal(t, e.idp.ClientSecret, string(pt))
}

// fakeClock 是可手动推进的时钟，用于限速与过期测试。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestSubmit_错误令牌受限速且窗口后恢复(t *testing.T) {
	clock := newFakeClock()
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, func(o *auth.Options) { o.Now = clock.Now })
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	e := &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs, token: issuedTokens(logs)[0]}

	bad := e.req()
	bad.Token = "wrong"
	for i := 0; i < 5; i++ {
		require.ErrorIs(t, svc.Submit(ctxT(t), bad), auth.ErrInvalidToken, "第 %d 次", i+1)
	}
	require.ErrorIs(t, svc.Submit(ctxT(t), bad), auth.ErrRateLimited)
	require.ErrorIs(t, svc.Submit(ctxT(t), e.req()), auth.ErrRateLimited, "限速窗口内正确令牌也被拒绝，防止暴力枚举")
	require.Equal(t, auth.StateUninitialized, e.mustState(t))

	clock.Advance(61 * time.Second)
	require.NoError(t, svc.Submit(ctxT(t), e.req()), "窗口结束后正确令牌可用")
}

func TestSubmit_并发初始化只有一个成功(t *testing.T) {
	e := newEnv(t)
	// 让所有请求先读到同一版本再竞争写入。
	e.idp.Set(func(b *fakeidp.Behavior) { b.DiscoveryDelay = 300 * time.Millisecond })

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			req := e.req()
			req.ClientID = fmt.Sprintf("client-%d", i)
			errs[i] = e.svc.Submit(ctxT(t), req)
		}(i)
	}
	close(start)
	wg.Wait()

	var ok, conflict int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, auth.ErrConflict):
			conflict++
		default:
			t.Fatalf("出现非预期错误：%v", err)
		}
	}
	require.Equal(t, 1, ok, "并发初始化只能有一个成功")
	require.Equal(t, n-1, conflict)
	require.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))
}

func TestSubmit_未验证阶段可以重新提交配置(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.svc.Submit(ctxT(t), e.req()))

	again := e.req()
	again.ClientID = "client-2"
	require.NoError(t, e.svc.Submit(ctxT(t), again))

	var id string
	require.NoError(t, e.st.DB.Raw(`SELECT client_id FROM oidc_config`).Row().Scan(&id))
	require.Equal(t, "client-2", id)
}

func TestSubmit_discovery校验失败时拒绝且不写入(t *testing.T) {
	tests := []struct {
		name    string
		idp     func(b *fakeidp.Behavior)
		svcOpt  func(o *auth.Options)
		wantMsg string
	}{
		{"issuer 与配置不一致", func(b *fakeidp.Behavior) { b.DiscoveryIssuer = "https://evil.example.com" }, nil, "issuer"},
		{"缺少 jwks_uri", func(b *fakeidp.Behavior) { b.OmitDiscovery = []string{"jwks_uri"} }, nil, "jwks_uri"},
		{"缺少授权端点", func(b *fakeidp.Behavior) { b.OmitDiscovery = []string{"authorization_endpoint"} }, nil, "authorization_endpoint"},
		{"缺少令牌端点", func(b *fakeidp.Behavior) { b.OmitDiscovery = []string{"token_endpoint"} }, nil, "token_endpoint"},
		{"discovery 返回 500", func(b *fakeidp.Behavior) { b.DiscoveryStatus = 500 }, nil, "discovery"},
		{"响应超过上限", func(b *fakeidp.Behavior) { b.DiscoveryPadding = 64 * 1024 },
			func(o *auth.Options) { o.MaxResponseBytes = 16 * 1024 }, "discovery"},
		{"请求超时", func(b *fakeidp.Behavior) { b.DiscoveryDelay = 2 * time.Second },
			func(o *auth.Options) { o.HTTPTimeout = 150 * time.Millisecond }, "discovery"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := storetest.NewMigratedStore(t)
			svc, logs := newService(t, st, 1, tt.svcOpt)
			require.NoError(t, svc.Bootstrap(ctxT(t)))
			e := &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs, token: issuedTokens(logs)[0]}
			e.idp.Set(tt.idp)

			err := svc.Submit(ctxT(t), e.req())
			var verr *auth.ValidationError
			require.ErrorAs(t, err, &verr)
			require.Contains(t, err.Error(), tt.wantMsg)
			require.NotContains(t, err.Error(), e.idp.ClientSecret)
			require.Equal(t, auth.StateUninitialized, e.mustState(t), "校验失败不得改变状态")
		})
	}
}

func TestSubmit_issuer必须是HTTPS除非显式放宽(t *testing.T) {
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, func(o *auth.Options) { o.AllowInsecureLoopback = false })
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	e := &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs, token: issuedTokens(logs)[0]}

	err := svc.Submit(ctxT(t), e.req())
	var verr *auth.ValidationError
	require.ErrorAs(t, err, &verr)
	require.Contains(t, err.Error(), "HTTPS")
	require.Equal(t, auth.StateUninitialized, e.mustState(t))
}

func TestSubmit_放宽开关只对回环地址生效(t *testing.T) {
	e := newEnv(t) // AllowInsecureLoopback = true
	req := e.req()
	req.Issuer = "http://idp.example.com"

	err := e.svc.Submit(ctxT(t), req)
	var verr *auth.ValidationError
	require.ErrorAs(t, err, &verr)
	require.Contains(t, err.Error(), "HTTPS")
}

func TestSubmit_HTTPS提供方在严格模式下通过(t *testing.T) {
	idp := fakeidp.NewTLS(t)
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, func(o *auth.Options) {
		o.AllowInsecureLoopback = false
		o.Transport = idp.Client().Transport // 信任假 IdP 的自签证书
	})
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	e := &testEnv{svc: svc, st: st, idp: idp, logs: logs, token: issuedTokens(logs)[0]}
	req := e.req()
	req.RedirectURI = "https://delens.example.com/auth/callback"

	require.NoError(t, svc.Submit(ctxT(t), req))
	require.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))
}

func TestSubmit_输入校验(t *testing.T) {
	tests := []struct {
		name    string
		mod     func(r *auth.InitRequest)
		wantMsg string
	}{
		{"缺少 issuer", func(r *auth.InitRequest) { r.Issuer = "" }, "issuer"},
		{"缺少 client id", func(r *auth.InitRequest) { r.ClientID = "" }, "client id"},
		{"缺少 client secret", func(r *auth.InitRequest) { r.ClientSecret = "" }, "client secret"},
		{"redirect URI 为相对地址", func(r *auth.InitRequest) { r.RedirectURI = "/auth/callback" }, "redirect URI"},
		{"redirect URI 使用非回环 HTTP", func(r *auth.InitRequest) { r.RedirectURI = "http://delens.example.com/auth/callback" }, "HTTPS"},
		{"租户约束格式错误", func(r *auth.InitRequest) { r.TenantConstraint = "没有等号" }, "租户"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			req := e.req()
			tt.mod(&req)
			err := e.svc.Submit(ctxT(t), req)
			var verr *auth.ValidationError
			require.ErrorAs(t, err, &verr)
			require.Contains(t, err.Error(), tt.wantMsg)
			require.Equal(t, auth.StateUninitialized, e.mustState(t))
		})
	}
}

func TestBootstrap_库中配置无法解密时启动失败(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.svc.Submit(ctxT(t), e.req()))

	// 用另一把应用密钥模拟"只恢复了数据库、没有恢复密钥"。
	svc2, _ := newService(t, e.st, 2, nil)
	err := svc2.Bootstrap(ctxT(t))
	require.ErrorIs(t, err, auth.ErrDecrypt)
	require.Contains(t, err.Error(), "需同时恢复数据库与应用密钥")
	require.NotContains(t, err.Error(), e.idp.ClientSecret)

	// 未知的 key_version 同样无法解密。
	require.NoError(t, e.st.DB.Exec(`UPDATE oidc_config SET key_version = 2`).Error)
	svc1, _ := newService(t, e.st, 1, nil)
	require.ErrorIs(t, svc1.Bootstrap(ctxT(t)), auth.ErrDecrypt)
}

func TestBootstrap_重启后签发新令牌并使旧令牌失效(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.svc.Submit(ctxT(t), e.req()))

	svc2, logs2 := newService(t, e.st, 1, nil)
	require.NoError(t, svc2.Bootstrap(ctxT(t)), "configured_unverified 阶段且密钥正确时可正常启动")
	toks := issuedTokens(logs2)
	require.Len(t, toks, 1)
	require.NotEqual(t, e.token, toks[0])

	old := e.req()
	require.ErrorIs(t, svc2.Submit(ctxT(t), old), auth.ErrInvalidToken, "旧令牌必须失效")
	fresh := e.req()
	fresh.Token = toks[0]
	require.NoError(t, svc2.Submit(ctxT(t), fresh))
}
