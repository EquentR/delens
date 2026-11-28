//go:build integration

package auth_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ADR-0003 附录 B.5：state 必须与发起流程的浏览器绑定，防止登录 CSRF 与授权码注入。
func TestAuthorization_state与浏览器绑定(t *testing.T) {
	t.Run("绑定值每次流程不同且足够随机", func(t *testing.T) {
		e := newSessEnv(t, nil)
		a1, err := e.svc.StartLogin(ctxT(t))
		require.NoError(t, err)
		a2, err := e.svc.StartLogin(ctxT(t))
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(a1.Binding), 43, "至少 256 位随机")
		assert.NotEqual(t, a1.Binding, a2.Binding)
	})

	tests := []struct {
		name    string
		binding func(good string) string
		wantErr bool
	}{
		{"绑定一致", func(good string) string { return good }, false},
		{"绑定缺失", func(string) string { return "" }, true},
		{"绑定被替换", func(string) string { return "attacker-controlled-binding" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSessEnv(t, nil)
			au, err := e.svc.StartLogin(ctxT(t))
			require.NoError(t, err)
			cb := e.idp.Login(t, au.URL)

			res, err := e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), tt.binding(au.Binding))
			if tt.wantErr {
				requireReason(t, err, "binding")
				assert.Equal(t, 0, e.idp.TokenRequests()-1, "绑定不一致时不得向令牌端点换取授权码（除夹具激活外无新增请求）")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "user-1", res.Identity.Subject)
		})
	}

	t.Run("绑定不一致后 state 作废", func(t *testing.T) {
		e := newSessEnv(t, nil)
		au, err := e.svc.StartLogin(ctxT(t))
		require.NoError(t, err)
		cb := e.idp.Login(t, au.URL)
		_, err = e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), "wrong")
		requireReason(t, err, "binding")
		_, err = e.svc.CompleteAuthorization(ctxT(t), cb.Get("state"), cb.Get("code"), au.Binding)
		requireReason(t, err, "state")
	})
}
