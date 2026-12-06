package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/store"
)

func TestRun_配置非法时返回中文错误(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"serve"}, map[string]string{"DELENS_LOG_LEVEL": "loud"}, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_LOG_LEVEL")
}

func TestRun_拒绝OIDC环境变量(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"serve"}, map[string]string{"DELENS_OIDC_ISSUER": "https://x"}, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "初始化界面")
}

func TestRun_未知子命令报错(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"bogus"}, map[string]string{}, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
}

func TestRun_取消上下文后正常退出(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	err := run(ctx, []string{"serve", "--listen", "127.0.0.1:0"}, map[string]string{}, io.Discard, &out)
	assert.NoError(t, err)
}

func TestRun_migrate缺少数据库连接串时报错(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"migrate", "up"}, map[string]string{}, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DATABASE_URL")
}

func TestRun_migrate未知动作报错(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"migrate", "sideways"}, map[string]string{"DELENS_DATABASE_URL": "postgres://u:p@127.0.0.1:1/x"}, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sideways")
}

func TestRun_配置了数据库但缺少应用密钥时启动失败(t *testing.T) {
	var out bytes.Buffer
	env := map[string]string{"DELENS_DATABASE_URL": "postgres://u:p@127.0.0.1:1/x"}
	err := run(context.Background(), []string{"serve", "--listen", "127.0.0.1:0"}, env, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_APP_KEY")
}

func TestRun_应用密钥格式错误时启动失败且不回显密钥(t *testing.T) {
	var out bytes.Buffer
	env := map[string]string{"DELENS_DATABASE_URL": "postgres://u:p@127.0.0.1:1/x", "DELENS_APP_KEY": "SENTINEL-BAD-KEY"}
	err := run(context.Background(), []string{"serve", "--listen", "127.0.0.1:0"}, env, io.Discard, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_APP_KEY")
	assert.NotContains(t, err.Error(), "SENTINEL-BAD-KEY")
}

// TestToUpstreamAccounts_跳过空地址与自动补齐协议路径 验证 DB 有效账号到上游账号池结构的映射。
func TestToUpstreamAccounts_自动补齐协议路径并映射字段(t *testing.T) {
	eff := []store.EffectiveUpstreamAccount{
		{
			UpstreamAccount: store.UpstreamAccount{
				ID: 1, Protocol: "systemone", Name: "p1", BaseURL: "https://api.example.com/v1",
				TimeoutMS: 3000, Model: "glm-5", Priority: 10, Weight: 2, Enabled: true, HasCredential: true,
			},
			Credential: "k1",
		},
		{
			UpstreamAccount: store.UpstreamAccount{
				ID: 2, Protocol: "decisions", Name: "p2", BaseURL: "https://api2.example.com/base/",
				Priority: 5, Weight: 1, Enabled: true, HasCredential: true,
			},
			Credential: "k2",
		},
	}
	accs := toUpstreamAccounts(eff)
	require.Len(t, accs, 2)
	assert.Equal(t, "https://api.example.com/v1/systemone", accs[0].URL)
	assert.Equal(t, "glm-5", accs[0].Model)
	assert.Equal(t, 10, accs[0].Priority)
	assert.Equal(t, 2, accs[0].Weight)
	assert.Equal(t, 3*time.Second, accs[0].Timeout)
	assert.Equal(t, "https://api2.example.com/base/decisions", accs[1].URL)
}

func TestRun_serve日志按Stdout终端格式与FileJSON格式输出(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logFile := filepath.Join(t.TempDir(), "delens.log")
	var stdout, stderr bytes.Buffer
	err := run(
		ctx,
		[]string{"serve", "--listen", "127.0.0.1:0"},
		map[string]string{"DELENS_LOG_FILE": logFile},
		&stdout,
		&stderr,
	)
	require.NoError(t, err)

	termOut := stdout.String()
	assert.Contains(t, termOut, "\tINFO\t")
	assert.Contains(t, termOut, "DeLens 已启动")
	assert.False(t, json.Valid([]byte(strings.Split(strings.TrimSpace(termOut), "\n")[0])))

	raw, err := os.ReadFile(logFile)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.NotEmpty(t, lines)
	var first map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &first))
	assert.Equal(t, "WARN", first["level"])
}

func TestRouterConfigFrom_透传配置项(t *testing.T) {
	cfg := config.Config{
		FixturesMinLevel:     "captured",
		DefaultDegradePolicy: "close",
		ExtractMaxDepth:      8,
		ExtractMaxBytes:      2048,
	}
	rc := routerConfigFrom(cfg)
	assert.Equal(t, fixture.LevelCaptured, rc.MinLevel)
	assert.Equal(t, router.PolicyClose, rc.DefaultPolicy)
	assert.Equal(t, 8, rc.ExtractMaxDepth)
	assert.Equal(t, 2048, rc.ExtractMaxBytes)
}
