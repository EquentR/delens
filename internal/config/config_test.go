package config_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
)

func TestLoad_默认值(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)

	assert.Equal(t, ":8080", cfg.ListenAddr)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "", cfg.LogFile)
	assert.True(t, cfg.LogRotation)
	assert.Equal(t, 100, cfg.LogMaxSize)
	assert.Equal(t, 7, cfg.LogMaxAge)
	assert.Equal(t, 3, cfg.LogMaxBackups)
	assert.True(t, cfg.LogCompress)
	assert.Equal(t, int64(16<<20), cfg.MaxRequestBytes)
	assert.Equal(t, 15*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 16, cfg.ExtractMaxDepth)
	assert.Equal(t, 64*1024, cfg.ExtractMaxBytes)
	assert.Equal(t, "doc-derived", cfg.FixturesMinLevel)
	assert.Equal(t, "open", cfg.DefaultDegradePolicy)
	assert.Empty(t, cfg.Warnings)
}

func TestLoad_环境变量覆盖(t *testing.T) {
	cfg, err := config.Load(map[string]string{
		"DELENS_LISTEN_ADDR":            "127.0.0.1:9000",
		"DELENS_LOG_LEVEL":              "debug",
		"DELENS_LOG_FILE":               "logs/delens.log",
		"DELENS_LOG_ROTATION":           "false",
		"DELENS_LOG_MAX_SIZE":           "50",
		"DELENS_LOG_MAX_AGE":            "14",
		"DELENS_LOG_MAX_BACKUPS":        "5",
		"DELENS_LOG_COMPRESS":           "false",
		"DELENS_MAX_REQUEST_BYTES":      "2048",
		"DELENS_SHUTDOWN_TIMEOUT":       "3s",
		"DELENS_EXTRACT_MAX_DEPTH":      "8",
		"DELENS_EXTRACT_MAX_BYTES":      "1024",
		"DELENS_FIXTURES_MIN_LEVEL":     "captured",
		"DELENS_DEFAULT_DEGRADE_POLICY": "close",
	}, nil)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:9000", cfg.ListenAddr)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "logs/delens.log", cfg.LogFile)
	assert.False(t, cfg.LogRotation)
	assert.Equal(t, 50, cfg.LogMaxSize)
	assert.Equal(t, 14, cfg.LogMaxAge)
	assert.Equal(t, 5, cfg.LogMaxBackups)
	assert.False(t, cfg.LogCompress)
	assert.Equal(t, int64(2048), cfg.MaxRequestBytes)
	assert.Equal(t, 3*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 8, cfg.ExtractMaxDepth)
	assert.Equal(t, 1024, cfg.ExtractMaxBytes)
	assert.Equal(t, "captured", cfg.FixturesMinLevel)
	assert.Equal(t, "close", cfg.DefaultDegradePolicy)
}

func TestLoad_命令行标志优先于环境变量(t *testing.T) {
	cfg, err := config.Load(
		map[string]string{"DELENS_LISTEN_ADDR": ":9000", "DELENS_LOG_LEVEL": "warn", "DELENS_LOG_FILE": "env.log"},
		[]string{"--listen", ":9100", "--log-level", "error", "--log-file", "flag.log"},
	)
	require.NoError(t, err)
	assert.Equal(t, ":9100", cfg.ListenAddr)
	assert.Equal(t, "error", cfg.LogLevel)
	assert.Equal(t, "flag.log", cfg.LogFile)
}

func TestLoad_非法值启动失败并给出中文说明(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"日志级别非法", map[string]string{"DELENS_LOG_LEVEL": "loud"}, "DELENS_LOG_LEVEL"},
		{"日志轮转开关非法", map[string]string{"DELENS_LOG_ROTATION": "maybe"}, "DELENS_LOG_ROTATION"},
		{"日志压缩开关非法", map[string]string{"DELENS_LOG_COMPRESS": "maybe"}, "DELENS_LOG_COMPRESS"},
		{"日志单文件上限非正数", map[string]string{"DELENS_LOG_MAX_SIZE": "0"}, "DELENS_LOG_MAX_SIZE"},
		{"日志保留天数负数", map[string]string{"DELENS_LOG_MAX_AGE": "-1"}, "DELENS_LOG_MAX_AGE"},
		{"日志保留份数负数", map[string]string{"DELENS_LOG_MAX_BACKUPS": "-1"}, "DELENS_LOG_MAX_BACKUPS"},
		{"请求上限非数字", map[string]string{"DELENS_MAX_REQUEST_BYTES": "abc"}, "DELENS_MAX_REQUEST_BYTES"},
		{"请求上限非正数", map[string]string{"DELENS_MAX_REQUEST_BYTES": "0"}, "DELENS_MAX_REQUEST_BYTES"},
		{"退出超时非法", map[string]string{"DELENS_SHUTDOWN_TIMEOUT": "soon"}, "DELENS_SHUTDOWN_TIMEOUT"},
		{"抽取深度非正数", map[string]string{"DELENS_EXTRACT_MAX_DEPTH": "-1"}, "DELENS_EXTRACT_MAX_DEPTH"},
		{"fixture 等级非法", map[string]string{"DELENS_FIXTURES_MIN_LEVEL": "bogus"}, "DELENS_FIXTURES_MIN_LEVEL"},
		{"默认降级策略非法", map[string]string{"DELENS_DEFAULT_DEGRADE_POLICY": "deny"}, "DELENS_DEFAULT_DEGRADE_POLICY"},
		{"监听地址为空", map[string]string{"DELENS_LISTEN_ADDR": " "}, "DELENS_LISTEN_ADDR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(tc.env, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestLoad_未知命令行标志报错(t *testing.T) {
	_, err := config.Load(map[string]string{}, []string{"--no-such-flag"})
	require.Error(t, err)
}

func TestLoad_未知DELENS键仅告警(t *testing.T) {
	cfg, err := config.Load(map[string]string{"DELENS_TYPO_KEY": "x", "OTHER_VAR": "y"}, nil)
	require.NoError(t, err)
	require.Len(t, cfg.Warnings, 1)
	assert.Contains(t, cfg.Warnings[0], "DELENS_TYPO_KEY")
}

func TestLoad_拒绝OIDC环境变量(t *testing.T) {
	// OIDC 配置只能通过初始化界面写入数据库（G3）。
	for _, key := range []string{"DELENS_OIDC_ISSUER", "DELENS_OIDC_CLIENT_SECRET", "DELENS_OIDC_"} {
		t.Run(key, func(t *testing.T) {
			_, err := config.Load(map[string]string{key: "x"}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "初始化界面")
		})
	}
}

func TestConfig_不含OIDC字段(t *testing.T) {
	typ := reflect.TypeOf(config.Config{})
	for i := 0; i < typ.NumField(); i++ {
		assert.NotContains(t, strings.ToLower(typ.Field(i).Name), "oidc", "配置结构不得包含任何 OIDC 字段")
	}
}

func TestLoad_上游默认值(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)

	assert.Empty(t, cfg.UpstreamSystemOneURL)
	assert.Empty(t, cfg.UpstreamDecisionsURL)
	assert.Equal(t, 30*time.Second, cfg.UpstreamTimeout)
	assert.Equal(t, int64(4<<20), cfg.UpstreamMaxResponseBytes)
}

func TestLoad_上游环境变量覆盖(t *testing.T) {
	cfg, err := config.Load(map[string]string{
		"DELENS_UPSTREAM_SYSTEMONE_URL":      "https://s1.example.com/v1/systemone",
		"DELENS_UPSTREAM_DECISIONS_URL":      "http://127.0.0.1:9001/decide",
		"DELENS_UPSTREAM_TIMEOUT":            "5s",
		"DELENS_UPSTREAM_MAX_RESPONSE_BYTES": "2048",
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "https://s1.example.com/v1/systemone", cfg.UpstreamSystemOneURL)
	assert.Equal(t, "http://127.0.0.1:9001/decide", cfg.UpstreamDecisionsURL)
	assert.Equal(t, 5*time.Second, cfg.UpstreamTimeout)
	assert.Equal(t, int64(2048), cfg.UpstreamMaxResponseBytes)
}

func TestLoad_上游非法值启动失败且不回显取值(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"SystemOne 地址无 scheme", map[string]string{"DELENS_UPSTREAM_SYSTEMONE_URL": "s1.example.com/x"}, "DELENS_UPSTREAM_SYSTEMONE_URL"},
		{"Decisions 地址 scheme 非法", map[string]string{"DELENS_UPSTREAM_DECISIONS_URL": "ftp://h/x"}, "DELENS_UPSTREAM_DECISIONS_URL"},
		{"地址无主机", map[string]string{"DELENS_UPSTREAM_DECISIONS_URL": "https:///x"}, "DELENS_UPSTREAM_DECISIONS_URL"},
		{"地址内嵌凭证", map[string]string{"DELENS_UPSTREAM_SYSTEMONE_URL": "https://SENTINEL-USER:SENTINEL-PASS@h/x"}, "DELENS_UPSTREAM_SYSTEMONE_URL"},
		{"超时非法", map[string]string{"DELENS_UPSTREAM_TIMEOUT": "soon"}, "DELENS_UPSTREAM_TIMEOUT"},
		{"超时非正", map[string]string{"DELENS_UPSTREAM_TIMEOUT": "0s"}, "DELENS_UPSTREAM_TIMEOUT"},
		{"响应上限非数字", map[string]string{"DELENS_UPSTREAM_MAX_RESPONSE_BYTES": "big"}, "DELENS_UPSTREAM_MAX_RESPONSE_BYTES"},
		{"响应上限非正", map[string]string{"DELENS_UPSTREAM_MAX_RESPONSE_BYTES": "0"}, "DELENS_UPSTREAM_MAX_RESPONSE_BYTES"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(tc.env, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), "SENTINEL")
		})
	}
}

func TestLoad_上游凭证键是已知键且不进入Config(t *testing.T) {
	// 凭证由 internal/upstream 直接从环境读取：不告警、不进入 Config、不出现在 Warnings。
	cfg, err := config.Load(map[string]string{
		"DELENS_UPSTREAM_SYSTEMONE_API_KEY": "SENTINEL-KEY-1",
		"DELENS_UPSTREAM_DECISIONS_API_KEY": "SENTINEL-KEY-2",
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, cfg.Warnings)

	typ := reflect.TypeOf(config.Config{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.ToLower(typ.Field(i).Name)
		for _, bad := range []string{"apikey", "secret", "token", "credential", "password"} {
			assert.NotContains(t, name, bad, "配置结构不得包含凭证字段")
		}
	}
	assert.NotContains(t, fmt.Sprintf("%+v", cfg), "SENTINEL")
}

func TestLoad_应用密钥与开发开关是已知键不产生告警(t *testing.T) {
	// 这两个键由 internal/auth 直接读取，不进入 Config（配置结构不含密钥与 OIDC 字段）。
	cfg, err := config.Load(map[string]string{"DELENS_APP_KEY": "x", "DELENS_DEV_ALLOW_HTTP_ISSUER": "true"}, nil)
	require.NoError(t, err)
	assert.Empty(t, cfg.Warnings)
}
