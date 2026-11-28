//go:build integration

package auth_test

import (
	"context"
	"errors"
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

func requireReason(t *testing.T, err error, reason auth.CallbackReason) {
	t.Helper()
	require.ErrorIs(t, err, auth.ErrCallbackInvalid)
	var cerr *auth.CallbackError
	require.True(t, errors.As(err, &cerr))
	require.Equal(t, reason, cerr.Reason, "错误：%v", err)
}

// testEnv 聚合一个服务实例所需的全部测试依赖。
type testEnv struct {
	svc  *auth.InitService
	st   *store.Store
	idp  *fakeidp.Server
	logs *observer.ObservedLogs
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

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	st := storetest.NewMigratedStore(t)
	svc, logs := newService(t, st, 1, nil)
	require.NoError(t, svc.Bootstrap(ctxT(t)))
	return &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs}
}

const testRedirectURI = "http://127.0.0.1:18080/auth/callback"

// req 返回一份对本环境假 IdP 有效的 OIDC 配置请求。
func (e *testEnv) req() auth.UpdateRequest {
	return auth.UpdateRequest{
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

// fakeClock 是可手动推进的时钟。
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

func TestBootstrap_库中配置无法解密时启动失败(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.UpdateOIDC(ctxT(t), e.req())
	require.NoError(t, err)

	// 用另一把应用密钥模拟"只恢复了数据库、没有恢复密钥"。
	svc2, _ := newService(t, e.st, 2, nil)
	err = svc2.Bootstrap(ctxT(t))
	require.ErrorIs(t, err, auth.ErrDecrypt)
	require.Contains(t, err.Error(), "需同时恢复数据库与应用密钥")
	require.NotContains(t, err.Error(), e.idp.ClientSecret)

	// 未知的 key_version 同样无法解密。
	require.NoError(t, e.st.DB.Exec(`UPDATE oidc_config SET key_version = 2`).Error)
	svc1, _ := newService(t, e.st, 1, nil)
	require.ErrorIs(t, svc1.Bootstrap(ctxT(t)), auth.ErrDecrypt)
}
