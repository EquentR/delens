package config_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
)

func writeYAML(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "delens.yaml")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

const validYAML = `
listen_addr: "127.0.0.1:9100"
log_level: debug
max_request_bytes: 2048
shutdown_timeout: 3s
app_key: PLACEHOLDER_APP_KEY
dev_allow_http_issuer: "true"
extract:
  max_depth: 8
  max_bytes: 1024
database:
  url: postgres://delens:delens@localhost:55432/delens?sslmode=disable
  max_conns: 5
  conn_budget: 12
  rules_reconcile_interval: 5m
upstream:
  systemone_url: https://s1.example.com/v1/systemone
  decisions_url: https://d.example.com/v1/decisions
  systemone_api_key: SENTINEL-KEY-S1
  decisions_api_key: SENTINEL-KEY-D
  timeout: 5s
  max_response_bytes: 2048
`

func TestLoad_配置文件提供全部启动参数(t *testing.T) {
	path := writeYAML(t, validYAML)
	cfg, err := config.Load(map[string]string{}, []string{"--config", path})
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:9100", cfg.ListenAddr)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, int64(2048), cfg.MaxRequestBytes)
	assert.Equal(t, 3*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 8, cfg.ExtractMaxDepth)
	assert.Equal(t, 1024, cfg.ExtractMaxBytes)
	assert.Equal(t, "postgres://delens:delens@localhost:55432/delens?sslmode=disable", cfg.DatabaseURL)
	assert.Equal(t, 5, cfg.DBMaxConns)
	assert.Equal(t, 12, cfg.DBConnBudget)
	assert.Equal(t, 5*time.Minute, cfg.RulesReconcileInterval)
	assert.Equal(t, "https://s1.example.com/v1/systemone", cfg.UpstreamSystemOneURL)
	assert.Equal(t, "https://d.example.com/v1/decisions", cfg.UpstreamDecisionsURL)
	assert.Equal(t, 5*time.Second, cfg.UpstreamTimeout)
	assert.Equal(t, int64(2048), cfg.UpstreamMaxResponseBytes)
}

func TestLoad_配置文件机密经Secrets返回且不进入Config(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	yaml := validYAML
	yaml = strings.ReplaceAll(yaml, "PLACEHOLDER_APP_KEY", key)
	path := writeYAML(t, yaml)

	cfg, sec, err := config.LoadWithSecrets(map[string]string{}, []string{"--config", path})
	require.NoError(t, err)
	assert.Equal(t, key, sec.AppKey)
	assert.Equal(t, "SENTINEL-KEY-S1", sec.SystemOneAPIKey)
	assert.Equal(t, "SENTINEL-KEY-D", sec.DecisionsAPIKey)
	assert.Equal(t, "true", sec.DevAllowHTTPIssuer)

	// 机密不得泄漏进 Config 的字符串表示。
	assert.NotContains(t, fmt.Sprintf("%+v", cfg), "SENTINEL")
	assert.NotContains(t, fmt.Sprintf("%+v", cfg), key)
}

func TestSecrets_环境变量优先于配置文件(t *testing.T) {
	sec := config.Secrets{AppKey: "from-file", SystemOneAPIKey: "k1"}
	orig := map[string]string{"DELENS_APP_KEY": "from-env"}
	env := sec.ApplySecrets(orig)
	assert.Equal(t, "from-env", env["DELENS_APP_KEY"])
	assert.Equal(t, "k1", env["DELENS_UPSTREAM_SYSTEMONE_API_KEY"])

	// 原映射不被修改。
	_, ok := orig["DELENS_UPSTREAM_SYSTEMONE_API_KEY"]
	assert.False(t, ok)
}

func TestLoad_环境变量优先于配置文件(t *testing.T) {
	path := writeYAML(t, validYAML)
	cfg, err := config.Load(
		map[string]string{"DELENS_LISTEN_ADDR": ":9200"},
		[]string{"--config", path},
	)
	require.NoError(t, err)
	assert.Equal(t, ":9200", cfg.ListenAddr)
	// 未覆盖的项仍取配置文件值。
	assert.Equal(t, "debug", cfg.LogLevel)
}

func TestLoad_命令行标志优先于配置文件(t *testing.T) {
	path := writeYAML(t, validYAML)
	cfg, err := config.Load(map[string]string{}, []string{"--config", path, "--listen", ":9300"})
	require.NoError(t, err)
	assert.Equal(t, ":9300", cfg.ListenAddr)
}

func TestLoad_DELENS_CONFIG环境变量指定配置文件(t *testing.T) {
	path := writeYAML(t, validYAML)
	cfg, err := config.Load(map[string]string{"DELENS_CONFIG": path}, nil)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9100", cfg.ListenAddr)
}

func TestLoad_配置文件等号形式(t *testing.T) {
	path := writeYAML(t, validYAML)
	cfg, err := config.Load(map[string]string{}, []string{"--config=" + path})
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9100", cfg.ListenAddr)
}

func TestLoad_配置文件不存在时报错(t *testing.T) {
	_, err := config.Load(map[string]string{}, []string{"--config", filepath.Join(t.TempDir(), "missing.yaml")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取配置文件")
}

func TestLoad_配置文件未知字段被拒绝(t *testing.T) {
	path := writeYAML(t, "listen_addr: ':9100'\ntypo_key: 1\n")
	_, err := config.Load(map[string]string{}, []string{"--config", path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "typo_key")
}

func TestLoad_配置文件拒绝OIDC节(t *testing.T) {
	path := writeYAML(t, "oidc:\n  issuer: https://idp.example.com\n")
	_, err := config.Load(map[string]string{}, []string{"--config", path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OIDC")
}

func TestLoad_配置文件时长非法时报错(t *testing.T) {
	path := writeYAML(t, "shutdown_timeout: soon\n")
	_, err := config.Load(map[string]string{}, []string{"--config", path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutdown_timeout")
}

func TestLoad_配置文件校验与环境变量一致(t *testing.T) {
	// 配置文件中的非法取值同样触发校验，且错误信息指明环境变量键名。
	path := writeYAML(t, "log_level: loud\n")
	_, err := config.Load(map[string]string{}, []string{"--config", path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_LOG_LEVEL")
}

func TestLoad_config标志缺少值时报错(t *testing.T) {
	_, err := config.Load(map[string]string{}, []string{"--config"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "配置文件路径")
}
