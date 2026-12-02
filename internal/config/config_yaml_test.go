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
default_degrade_policy: close
fixtures:
  min_level: captured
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
	assert.Equal(t, "captured", cfg.FixturesMinLevel)
	assert.Equal(t, "close", cfg.DefaultDegradePolicy)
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

func TestSecrets_合并时环境变量优先于配置文件(t *testing.T) {
	// 合并语义见 MergeSecrets 的专项测试（secrets_merge_test.go）；
	// 这里验证 YAML 机密与 env 在装配层的组合行为。
	sec := config.Secrets{AppKey: "from-file", SystemOneAPIKey: "k1"}
	m := config.MergeSecrets(sec, map[string]string{"DELENS_APP_KEY": "from-env"})
	assert.Equal(t, "from-env", m.AppKey)
	assert.Equal(t, "k1", m.SystemOneAPIKey)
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

func TestLoad_配置文件支持log节与显式关闭轮转压缩(t *testing.T) {
	path := writeYAML(t, `
log:
  level: warn
  file: /var/log/delens/app.log
  rotation: false
  max_size: 200
  max_age: 0
  max_backups: 0
  compress: false
`)
	cfg, err := config.Load(map[string]string{}, []string{"--config", path})
	require.NoError(t, err)
	assert.Equal(t, "warn", cfg.LogLevel)
	assert.Equal(t, "/var/log/delens/app.log", cfg.LogFile)
	assert.False(t, cfg.LogRotation)
	assert.Equal(t, 200, cfg.LogMaxSize)
	assert.Equal(t, 0, cfg.LogMaxAge)
	assert.Equal(t, 0, cfg.LogMaxBackups)
	assert.False(t, cfg.LogCompress)
}

func TestLoad_配置文件仅指定log_file时保留默认轮转与压缩(t *testing.T) {
	path := writeYAML(t, "log:\n  file: logs/delens.log\n")
	cfg, err := config.Load(map[string]string{}, []string{"--config", path})
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "logs/delens.log", cfg.LogFile)
	assert.True(t, cfg.LogRotation)
	assert.Equal(t, 100, cfg.LogMaxSize)
	assert.Equal(t, 7, cfg.LogMaxAge)
	assert.Equal(t, 3, cfg.LogMaxBackups)
	assert.True(t, cfg.LogCompress)
}

func TestLoad_示例配置文件可正常解析(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, []string{"--config", filepath.Join("..", "..", "docs", "examples", "server.example.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "", cfg.LogFile)
	assert.True(t, cfg.LogRotation)
	assert.Equal(t, 100, cfg.LogMaxSize)
	assert.Equal(t, 7, cfg.LogMaxAge)
	assert.Equal(t, 3, cfg.LogMaxBackups)
	assert.True(t, cfg.LogCompress)
}
