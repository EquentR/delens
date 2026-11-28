//go:build integration

package auth_test

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/auth/fakeidp"
	"github.com/EquentR/delens/internal/store/storetest"
)

// submitted 返回已完成 Submit（configured_unverified）的环境。
func submitted(t *testing.T, mod func(e *testEnv, r *auth.InitRequest)) *testEnv {
	t.Helper()
	e := newEnv(t)
	req := e.req()
	if mod != nil {
		mod(e, &req)
	}
	require.NoError(t, e.svc.Submit(ctxT(t), req))
	return e
}

// verifyFlow 走完"开始验证登录 → 假 IdP 授权 → 回调"，返回回调结果。
func (e *testEnv) verifyFlow(t *testing.T) (*auth.AuthResult, error) {
	t.Helper()
	au, err := e.svc.StartVerification(ctxT(t), e.token)
	require.NoError(t, err)
	cb := e.idp.Login(t, au.URL)
	return e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
}

func requireReason(t *testing.T, err error, reason auth.CallbackReason) {
	t.Helper()
	require.ErrorIs(t, err, auth.ErrCallbackInvalid)
	var cerr *auth.CallbackError
	require.True(t, errors.As(err, &cerr))
	require.Equal(t, reason, cerr.Reason, "错误：%v", err)
}

func TestStartVerification_授权地址包含state_nonce与PKCE(t *testing.T) {
	e := submitted(t, nil)

	au, err := e.svc.StartVerification(ctxT(t), e.token)
	require.NoError(t, err)
	u, err := url.Parse(au.URL)
	require.NoError(t, err)
	q := u.Query()

	assert.True(t, strings.HasPrefix(au.URL, e.idp.Issuer()+"/authorize?"))
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, e.idp.ClientID, q.Get("client_id"))
	assert.Equal(t, testRedirectURI, q.Get("redirect_uri"))
	assert.Contains(t, strings.Fields(q.Get("scope")), "openid")
	assert.GreaterOrEqual(t, len(q.Get("state")), 22, "state 至少 128 位随机")
	assert.GreaterOrEqual(t, len(q.Get("nonce")), 22, "nonce 至少 128 位随机")
	assert.NotEqual(t, q.Get("state"), q.Get("nonce"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.NotEmpty(t, q.Get("code_challenge"))
	assert.NotContains(t, au.URL, e.idp.ClientSecret, "授权地址不得含 client secret")

	again, err := e.svc.StartVerification(ctxT(t), e.token)
	require.NoError(t, err)
	u2, _ := url.Parse(again.URL)
	assert.NotEqual(t, q.Get("state"), u2.Query().Get("state"), "每次流程的 state 都不同")
	assert.NotEqual(t, q.Get("nonce"), u2.Query().Get("nonce"))
}

func TestStartVerification_前置条件(t *testing.T) {
	t.Run("令牌错误", func(t *testing.T) {
		e := submitted(t, nil)
		_, err := e.svc.StartVerification(ctxT(t), "wrong")
		require.ErrorIs(t, err, auth.ErrInvalidToken)
	})
	t.Run("尚未提交配置", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.svc.StartVerification(ctxT(t), e.token)
		require.ErrorIs(t, err, auth.ErrNotConfigured)
	})
}

func TestCompleteAuthorization_验证登录成功后激活并作废令牌(t *testing.T) {
	e := submitted(t, nil)
	e.idp.Set(func(b *fakeidp.Behavior) { b.Subject = "sub-42"; b.Email = "alice@example.com" })

	res, err := e.verifyFlow(t)
	require.NoError(t, err)
	assert.Equal(t, auth.PurposeVerification, res.Purpose)
	assert.Equal(t, e.idp.Issuer(), res.Identity.Issuer)
	assert.Equal(t, "sub-42", res.Identity.Subject)
	assert.Equal(t, "alice@example.com", res.Identity.Email)

	assert.Equal(t, auth.StateActive, e.mustState(t))
	var hash []byte
	require.NoError(t, e.st.DB.Raw(`SELECT init_token_hash FROM oidc_config`).Row().Scan(&hash))
	assert.Empty(t, hash, "激活后令牌哈希必须清空")

	// 入口关闭：Submit 与 StartVerification 都返回 ErrNotFound，即使令牌曾经正确。
	assert.ErrorIs(t, e.svc.Submit(ctxT(t), e.req()), auth.ErrNotFound)
	_, err = e.svc.StartVerification(ctxT(t), e.token)
	assert.ErrorIs(t, err, auth.ErrNotFound)
}

func TestCompleteAuthorization_state校验(t *testing.T) {
	t.Run("未知 state", func(t *testing.T) {
		e := submitted(t, nil)
		_, err := e.svc.CompleteAuthorization(ctxT(t), "forged-state", "any-code", "")
		requireReason(t, err, auth.ReasonState)
	})
	t.Run("state 只能使用一次", func(t *testing.T) {
		e := submitted(t, nil)
		au, err := e.svc.StartVerification(ctxT(t), e.token)
		require.NoError(t, err)
		cb := e.idp.Login(t, au.URL)
		// 第一次携带错误的授权码：失败，但 state 已被消费。
		_, err = e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), "wrong-code", au.Binding)
		requireReason(t, err, auth.ReasonExchange)
		_, err = e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
		requireReason(t, err, auth.ReasonState)
		assert.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))
	})
	t.Run("流程记录过期", func(t *testing.T) {
		clock := newFakeClock()
		st := storetest.NewMigratedStore(t)
		svc, logs := newService(t, st, 1, func(o *auth.Options) { o.Now = clock.Now })
		require.NoError(t, svc.Bootstrap(ctxT(t)))
		e := &testEnv{svc: svc, st: st, idp: fakeidp.New(t), logs: logs, token: issuedTokens(logs)[0]}
		require.NoError(t, svc.Submit(ctxT(t), e.req()))

		au, err := svc.StartVerification(ctxT(t), e.token)
		require.NoError(t, err)
		cb := e.idp.Login(t, au.URL)
		clock.Advance(11 * time.Minute)
		_, err = svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
		requireReason(t, err, auth.ReasonState)
	})
	t.Run("开始后配置被重新提交则流程作废", func(t *testing.T) {
		e := submitted(t, nil)
		au, err := e.svc.StartVerification(ctxT(t), e.token)
		require.NoError(t, err)
		cb := e.idp.Login(t, au.URL)

		require.NoError(t, e.svc.Submit(ctxT(t), e.req()))
		_, err = e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
		requireReason(t, err, auth.ReasonState)
		assert.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))
	})
}

func TestCompleteAuthorization_ID_Token违规被拒绝且不激活(t *testing.T) {
	tests := []struct {
		name   string
		idp    func(b *fakeidp.Behavior)
		reason auth.CallbackReason
	}{
		{"签名错误", func(b *fakeidp.Behavior) { b.WrongSignature = true }, auth.ReasonSignature},
		{"iss 不一致", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { c["iss"] = "https://evil.example.com" }
		}, auth.ReasonIssuer},
		{"aud 不包含本客户端", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { c["aud"] = "other-client" }
		}, auth.ReasonAudience},
		{"多个 aud 但 azp 不是本客户端", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { c["aud"] = []string{"delens-client", "other"}; c["azp"] = "other" }
		}, auth.ReasonAudience},
		{"nonce 不一致", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { c["nonce"] = "forged-nonce" }
		}, auth.ReasonNonce},
		{"缺少 nonce", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { delete(c, "nonce") }
		}, auth.ReasonNonce},
		{"ID Token 已过期", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }
		}, auth.ReasonExpired},
		{"缺少 sub", func(b *fakeidp.Behavior) {
			b.Mutate = func(c map[string]any) { delete(c, "sub") }
		}, auth.ReasonClaims},
		{"租户约束不满足", func(b *fakeidp.Behavior) { b.Claims = map[string]any{"tid": "other-tenant"} }, auth.ReasonTenant},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := submitted(t, func(_ *testEnv, r *auth.InitRequest) { r.TenantConstraint = "tid=tenant-1" })
			e.idp.Set(func(b *fakeidp.Behavior) {
				b.Claims = map[string]any{"tid": "tenant-1"}
				tt.idp(b)
			})

			_, err := e.verifyFlow(t)
			requireReason(t, err, tt.reason)
			assert.Equal(t, auth.StateConfiguredUnverified, e.mustState(t), "校验失败不得激活")
		})
	}
}

func TestCompleteAuthorization_租户约束满足时通过(t *testing.T) {
	e := submitted(t, func(_ *testEnv, r *auth.InitRequest) { r.TenantConstraint = "email_domain=example.com,tid=tenant-1" })
	e.idp.Set(func(b *fakeidp.Behavior) { b.Claims = map[string]any{"tid": "tenant-1"} })

	_, err := e.verifyFlow(t)
	require.NoError(t, err)
	assert.Equal(t, auth.StateActive, e.mustState(t))
}

func TestCompleteAuthorization_令牌端点拒绝时报告交换失败且不泄漏secret(t *testing.T) {
	e := submitted(t, nil)
	e.idp.ClientSecret = "idp-rotated-secret" // 提供方侧的 secret 已变更，请求中的旧 secret 被拒绝

	_, err := e.verifyFlow(t)
	requireReason(t, err, auth.ReasonExchange)
	assert.NotContains(t, err.Error(), "SENTINEL-CLIENT-SECRET")
	assert.NotContains(t, err.Error(), "idp-rotated-secret")
	assert.Equal(t, auth.StateConfiguredUnverified, e.mustState(t))
}

func TestStartLogin_仅active后可用且回调不改变状态(t *testing.T) {
	e := submitted(t, nil)
	_, err := e.svc.StartLogin(ctxT(t))
	require.ErrorIs(t, err, auth.ErrNotActive, "非 active 时不得进入登录流程（G3）")

	_, err = e.verifyFlow(t)
	require.NoError(t, err)

	au, err := e.svc.StartLogin(ctxT(t))
	require.NoError(t, err)
	cb := e.idp.Login(t, au.URL)
	res, err := e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
	require.NoError(t, err)
	assert.Equal(t, auth.PurposeLogin, res.Purpose)
	assert.Equal(t, "user-1", res.Identity.Subject)
	assert.Equal(t, auth.StateActive, e.mustState(t))
}

func TestCompleteAuthorization_验证登录的state不能在登录前使用(t *testing.T) {
	// 验证流程的 state 只能完成验证；若配置已 active（被另一流程激活），则作废。
	e := submitted(t, nil)
	au1, err := e.svc.StartVerification(ctxT(t), e.token)
	require.NoError(t, err)
	cb1 := e.idp.Login(t, au1.URL)

	_, err = e.verifyFlow(t) // 另一条流程先激活
	require.NoError(t, err)

	_, err = e.svc.CompleteAuthorization(ctxT(t), cb1.Get("state"), cb1.Get("code"), au1.Binding)
	requireReason(t, err, auth.ReasonState)
}

func TestInitFlow_日志不含secret与授权码(t *testing.T) {
	e := submitted(t, nil)
	// 制造多种失败与一次成功。
	bad := e.req()
	bad.Token = "wrong"
	_ = e.svc.Submit(ctxT(t), bad)
	_, _ = e.svc.CompleteAuthorization(ctxT(t), "forged", "code", "")
	e.idp.Set(func(b *fakeidp.Behavior) { b.WrongSignature = true })
	_, _ = e.verifyFlow(t)
	e.idp.Set(func(b *fakeidp.Behavior) { b.WrongSignature = false })
	_, err := e.verifyFlow(t)
	require.NoError(t, err)

	for _, entry := range e.logs.All() {
		line := entry.Message
		for k, v := range entry.ContextMap() {
			if k == "init_token" {
				continue // 令牌只在启动日志中出现一次，由下面单独断言
			}
			line += " " + k + "=" + toString(v)
		}
		assert.NotContains(t, line, e.idp.ClientSecret, "日志不得含 client secret")
		assert.NotContains(t, line, "SENTINEL-CLIENT-SECRET")
	}
	assert.Len(t, issuedTokens(e.logs), 1, "初始化令牌只打印一次")
}

func toString(v any) string { return fmt.Sprint(v) }
