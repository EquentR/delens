package config_test

import (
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
	assert.Equal(t, int64(1<<20), cfg.MaxRequestBytes)
	assert.Equal(t, 15*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 16, cfg.ExtractMaxDepth)
	assert.Equal(t, 64*1024, cfg.ExtractMaxBytes)
	assert.Empty(t, cfg.Warnings)
}

func TestLoad_环境变量覆盖(t *testing.T) {
	cfg, err := config.Load(map[string]string{
		"DELENS_LISTEN_ADDR":       "127.0.0.1:9000",
		"DELENS_LOG_LEVEL":         "debug",
		"DELENS_MAX_REQUEST_BYTES": "2048",
		"DELENS_SHUTDOWN_TIMEOUT":  "3s",
		"DELENS_EXTRACT_MAX_DEPTH": "8",
		"DELENS_EXTRACT_MAX_BYTES": "1024",
	}, nil)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:9000", cfg.ListenAddr)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, int64(2048), cfg.MaxRequestBytes)
	assert.Equal(t, 3*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 8, cfg.ExtractMaxDepth)
	assert.Equal(t, 1024, cfg.ExtractMaxBytes)
}

func TestLoad_命令行标志优先于环境变量(t *testing.T) {
	cfg, err := config.Load(
		map[string]string{"DELENS_LISTEN_ADDR": ":9000", "DELENS_LOG_LEVEL": "warn"},
		[]string{"--listen", ":9100", "--log-level", "error"},
	)
	require.NoError(t, err)
	assert.Equal(t, ":9100", cfg.ListenAddr)
	assert.Equal(t, "error", cfg.LogLevel)
}

func TestLoad_非法值启动失败并给出中文说明(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"日志级别非法", map[string]string{"DELENS_LOG_LEVEL": "loud"}, "DELENS_LOG_LEVEL"},
		{"请求上限非数字", map[string]string{"DELENS_MAX_REQUEST_BYTES": "abc"}, "DELENS_MAX_REQUEST_BYTES"},
		{"请求上限非正数", map[string]string{"DELENS_MAX_REQUEST_BYTES": "0"}, "DELENS_MAX_REQUEST_BYTES"},
		{"退出超时非法", map[string]string{"DELENS_SHUTDOWN_TIMEOUT": "soon"}, "DELENS_SHUTDOWN_TIMEOUT"},
		{"抽取深度非正数", map[string]string{"DELENS_EXTRACT_MAX_DEPTH": "-1"}, "DELENS_EXTRACT_MAX_DEPTH"},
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

func TestLoad_应用密钥与开发开关是已知键不产生告警(t *testing.T) {
	// 这两个键由 internal/auth 直接读取，不进入 Config（配置结构不含密钥与 OIDC 字段）。
	cfg, err := config.Load(map[string]string{"DELENS_APP_KEY": "x", "DELENS_DEV_ALLOW_HTTP_ISSUER": "true"}, nil)
	require.NoError(t, err)
	assert.Empty(t, cfg.Warnings)
}
