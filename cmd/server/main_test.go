package main

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/domain"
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

// TestBuildEndpoints拼接协议路径 验证 B3：无数据库模式下从 env/config 构建的
// 上游端点统一追加协议路径段。
func TestBuildEndpoints拼接协议路径(t *testing.T) {
	cfg := config.Config{
		UpstreamSystemOneURL: "https://api.example.com/v1",
		UpstreamDecisionsURL: "https://api2.example.com/base/",
	}
	env := map[string]string{
		"DELENS_UPSTREAM_SYSTEMONE_API_KEY": "k1",
		"DELENS_UPSTREAM_DECISIONS_API_KEY": "k2",
	}
	eps := buildEndpoints(cfg, env)
	assert.Equal(t, "https://api.example.com/v1/systemone", eps[domain.ProtocolSystemOne].URL)
	assert.Equal(t, "https://api2.example.com/base/decisions", eps[domain.ProtocolDecisions].URL)
}
