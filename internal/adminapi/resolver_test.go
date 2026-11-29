package adminapi_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
)

// TestResolverEnv端点拼接协议路径 验证 B3：env 配置的 base URL 在解析为
// 生效端点时统一追加协议路径段。
func TestResolverEnv端点拼接协议路径(t *testing.T) {
	env := map[string]string{
		"DELENS_UPSTREAM_SYSTEMONE_URL":     "https://api.example.com/v1",
		"DELENS_UPSTREAM_SYSTEMONE_API_KEY": "env-key",
	}
	// store 为 nil：纯 env 解析路径。
	r := adminapi.NewEnvUpstreamResolver(nil, env, 10*time.Second)
	eff, err := r.Resolve(context.Background(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com/v1/systemone", eff.Endpoint.URL)
	assert.Equal(t, "env", eff.Source)
}

// TestResolverEnv端点拼接幂等：已含协议路径段的 env URL 不重复拼接。
func TestResolverEnv端点拼接幂等(t *testing.T) {
	env := map[string]string{
		"DELENS_UPSTREAM_SYSTEMONE_URL":     "https://api.example.com/v1/systemone",
		"DELENS_UPSTREAM_SYSTEMONE_API_KEY": "env-key",
	}
	r := adminapi.NewEnvUpstreamResolver(nil, env, 10*time.Second)
	eff, err := r.Resolve(context.Background(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com/v1/systemone", eff.Endpoint.URL)
}
