package auth_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
)

func TestParseTenantConstraint_格式错误(t *testing.T) {
	for _, in := range []string{"没有等号", "=值", "tid=", "tid=|", "tid=a,,hd=b", "tid=a, hd"} {
		_, err := auth.ParseTenantConstraint(in)
		assert.Error(t, err, "%q 应被拒绝", in)
	}
}

func TestTenantConstraint_Check(t *testing.T) {
	tests := []struct {
		name       string
		constraint string
		claims     map[string]any
		ok         bool
	}{
		{"空约束不限制", "", map[string]any{}, true},
		{"声明匹配", "tid=abc", map[string]any{"tid": "abc"}, true},
		{"声明不匹配", "tid=abc", map[string]any{"tid": "xyz"}, false},
		{"声明缺失", "tid=abc", map[string]any{}, false},
		{"声明不是字符串", "tid=1", map[string]any{"tid": 1}, false},
		{"多个候选值任一匹配", "hd=a.com|b.com", map[string]any{"hd": "b.com"}, true},
		{"多个条件需同时满足-缺一不可", "tid=abc,hd=a.com", map[string]any{"tid": "abc"}, false},
		{"多个条件需同时满足-全部满足", "tid=abc,hd=a.com", map[string]any{"tid": "abc", "hd": "a.com"}, true},
		{"邮箱域匹配", "email_domain=example.com", map[string]any{"email": "u@example.com"}, true},
		{"邮箱域大小写不敏感", "email_domain=Example.COM", map[string]any{"email": "u@EXAMPLE.com"}, true},
		{"邮箱域不匹配", "email_domain=example.com", map[string]any{"email": "u@evil.com"}, false},
		{"子域不算匹配", "email_domain=example.com", map[string]any{"email": "u@sub.example.com"}, false},
		{"多个 @ 以最后一个为域", "email_domain=example.com", map[string]any{"email": "x@example.com@evil.com"}, false},
		{"缺少邮箱", "email_domain=example.com", map[string]any{}, false},
		{"邮箱未验证", "email_domain=example.com", map[string]any{"email": "u@example.com", "email_verified": false}, false},
		{"邮箱已验证", "email_domain=example.com", map[string]any{"email": "u@example.com", "email_verified": true}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := auth.ParseTenantConstraint(tt.constraint)
			require.NoError(t, err)
			err = c.Check(tt.claims)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
