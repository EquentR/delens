package adminapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/upstream"
)

// mergeTestParams 的行为契约（阶段 5c：连接测试参数混合逻辑下沉为纯函数）：
// 前端显式提供的参数优先，缺失的回落到已保存配置；凭证三态——
// nil（未提供）用已保存、空串清除、非空替换。返回错误表示前端输入非法。

func effForTest() EffectiveUpstream {
	return EffectiveUpstream{
		Endpoint: upstream.Endpoint{
			URL:     "https://saved.example.com/v1/systemone",
			APIKey:  upstream.NewSecret("saved-key"),
			Timeout: 8 * time.Second,
		},
		Timeout:      8 * time.Second,
		DefaultModel: "saved-model",
		Source:       "db",
	}
}

func TestMergeTestParams全空时回落已保存配置(t *testing.T) {
	ep, timeout, model, err := mergeTestParams(testUpstreamRequest{}, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://saved.example.com/v1/systemone", ep.URL)
	assert.Equal(t, "saved-key", ep.APIKey.Reveal())
	assert.Equal(t, 8*time.Second, timeout)
	assert.Equal(t, "saved-model", model)
}

func TestMergeTestParams前端参数优先且拼接协议路径(t *testing.T) {
	req := testUpstreamRequest{BaseURL: "https://new.example.com/v1", TimeoutMS: 3000, DefaultModel: "new-model"}
	ep, timeout, model, err := mergeTestParams(req, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://new.example.com/v1/systemone", ep.URL, "前端 base 经 EndpointURL 拼接")
	assert.Equal(t, 3*time.Second, timeout)
	assert.Equal(t, "new-model", model)
}

func TestMergeTestParams凭证三态(t *testing.T) {
	newCred := "new-key"
	empty := ""

	// nil：未提供 → 用已保存。
	ep, _, _, err := mergeTestParams(testUpstreamRequest{}, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "saved-key", ep.APIKey.Reveal())

	// 非空：替换。
	ep, _, _, err = mergeTestParams(testUpstreamRequest{Credential: &newCred}, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "new-key", ep.APIKey.Reveal())

	// 空串：清除。
	ep, _, _, err = mergeTestParams(testUpstreamRequest{Credential: &empty}, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.True(t, ep.APIKey.IsEmpty())
}

func TestMergeTestParams超时钳制到十五秒(t *testing.T) {
	// 连接测试是交互式操作，超时钳制在 15s 以内。
	_, timeout, _, err := mergeTestParams(testUpstreamRequest{TimeoutMS: 120000}, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, 15*time.Second, timeout)
}

func TestMergeTestParams无配置时返回空端点(t *testing.T) {
	none := EffectiveUpstream{Source: "none"}
	ep, _, _, err := mergeTestParams(testUpstreamRequest{}, none, domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Empty(t, ep.URL)
}

func TestMergeTestParams前端base拼接幂等(t *testing.T) {
	// 前端填的 base 已带协议路径段时不重复拼接。
	req := testUpstreamRequest{BaseURL: "https://x.example.com/v1/systemone"}
	ep, _, _, err := mergeTestParams(req, effForTest(), domain.ProtocolSystemOne)
	require.NoError(t, err)
	assert.Equal(t, "https://x.example.com/v1/systemone", ep.URL)
}

func TestMergeTestParams非法输入报错(t *testing.T) {
	// 非法 base（非 http）。
	_, _, _, err := mergeTestParams(testUpstreamRequest{BaseURL: "ftp://x"}, effForTest(), domain.ProtocolSystemOne)
	require.Error(t, err)

	// 超时越界。
	_, _, _, err = mergeTestParams(testUpstreamRequest{TimeoutMS: 999999}, effForTest(), domain.ProtocolSystemOne)
	require.Error(t, err)

	// 凭证含控制字符。
	bad := "key with space"
	_, _, _, err = mergeTestParams(testUpstreamRequest{Credential: &bad}, effForTest(), domain.ProtocolSystemOne)
	require.Error(t, err)
}
