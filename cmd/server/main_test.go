package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRun_配置非法时返回中文错误(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"serve"}, map[string]string{"DELENS_LOG_LEVEL": "loud"}, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_LOG_LEVEL")
}

func TestRun_拒绝OIDC环境变量(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"serve"}, map[string]string{"DELENS_OIDC_ISSUER": "https://x"}, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "初始化界面")
}

func TestRun_未知子命令报错(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"bogus"}, map[string]string{}, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
}

func TestRun_取消上下文后正常退出(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	err := run(ctx, []string{"serve", "--listen", "127.0.0.1:0"}, map[string]string{}, &out)
	assert.NoError(t, err)
}
