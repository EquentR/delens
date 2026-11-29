package adminapi_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/upstream"
)

// TestResolverEnv端点优先于数据库 验证 env 覆盖：装配层固化的 env 端点
// 在解析时优先返回，URL 直接使用（拼接已在装配层完成，见 main.buildEndpoints）。
func TestResolverEnv端点优先于数据库(t *testing.T) {
	envEps := map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {
			URL:     "https://api.example.com/v1/systemone",
			APIKey:  upstream.NewSecret("env-key"),
			Timeout: 10 * time.Second,
		},
	}
	// store 为 nil：纯 env 解析路径。
	r := adminapi.NewEnvUpstreamResolver(nil, envEps, 10*time.Second)
	eff, err := r.Resolve(context.Background(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com/v1/systemone", eff.Endpoint.URL)
	assert.Equal(t, "env", eff.Source)
}

// TestResolver无env覆盖时返回none：envEndpoints 不含该协议时回退到 DB/none。
func TestResolver无env覆盖时返回none(t *testing.T) {
	r := adminapi.NewEnvUpstreamResolver(nil, nil, 10*time.Second)
	eff, err := r.Resolve(context.Background(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "none", eff.Source)
}
