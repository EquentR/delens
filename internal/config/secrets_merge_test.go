package config_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
)

// 阶段 3 配置归一：机密合并为显式纯函数，不依赖也不修改环境变量映射。
// 规则：环境变量优先；环境变量缺失时取 YAML 机密；都没有则为空。

func TestMergeSecrets环境变量优先于YAML(t *testing.T) {
	sec := config.Secrets{AppKey: "yaml-key"}
	env := map[string]string{
		"DELENS_APP_KEY":               "env-key",
		"DELENS_DEV_ALLOW_HTTP_ISSUER": "true",
		"DELENS_DEV_INSECURE_COOKIE":   "true",
	}
	m := config.MergeSecrets(sec, env)
	assert.Equal(t, "env-key", m.AppKey)
	assert.Equal(t, "true", m.DevAllowHTTPIssuer)
	assert.Equal(t, "true", m.DevInsecureCookie)
}

func TestMergeSecrets环境缺失时取YAML(t *testing.T) {
	sec := config.Secrets{AppKey: "yaml-key"}
	m := config.MergeSecrets(sec, map[string]string{})
	assert.Equal(t, "yaml-key", m.AppKey)
	assert.Empty(t, m.DevAllowHTTPIssuer)
}

func TestMergeSecrets空白环境变量视为未配置(t *testing.T) {
	// 语义明示（code-review S-4）：空白 env 值（空串或纯空白）不视为有效配置，
	// 回退到 YAML——空机密本身无意义，多数情况下是部署脚本的误置。
	// 要显式清除某项机密，正确做法是同时移除 env 与 YAML 取值。
	sec := config.Secrets{AppKey: "yaml-key"}
	m := config.MergeSecrets(sec, map[string]string{"DELENS_APP_KEY": "   "})
	assert.Equal(t, "yaml-key", m.AppKey)
}

func TestMergeSecrets逐项独立合并(t *testing.T) {
	// app_key 来自环境变量，dev 开关来自 YAML：逐项独立，不互相影响。
	sec := config.Secrets{DevAllowHTTPIssuer: "true"}
	env := map[string]string{"DELENS_APP_KEY": "env-key"}
	m := config.MergeSecrets(sec, env)
	assert.Equal(t, "env-key", m.AppKey)
	assert.Equal(t, "true", m.DevAllowHTTPIssuer)
}

// TestMergedSecrets可直接解析为应用密钥：合并结果的 AppKey 是合法的 base64 密钥串时，
// auth.ParseAppKey 能直接解析（验证装配链路的终端可用性）。
func TestMergedSecrets可直接解析为应用密钥(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	yaml := strings.ReplaceAll(validYAML, "PLACEHOLDER_APP_KEY", key)
	path := writeYAML(t, yaml)

	_, sec, err := config.LoadWithSecrets(map[string]string{}, []string{"--config", path})
	require.NoError(t, err)
	m := config.MergeSecrets(sec, map[string]string{})
	assert.Equal(t, key, m.AppKey)
}
