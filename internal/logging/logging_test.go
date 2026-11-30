package logging_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/logging"
)

func TestNew_仅Stdout时使用终端格式(t *testing.T) {
	var stdout bytes.Buffer
	logger, closeFn, err := logging.New(logging.Config{
		Level:  "info",
		Stdout: &stdout,
	})
	require.NoError(t, err)
	defer func() { require.NoError(t, closeFn()) }()

	logger.Info("服务已启动", zap.String("addr", ":8080"), zap.Duration("耗时", 1500*time.Microsecond))
	logger.Debug("调试信息不输出")
	_ = logger.Sync()

	out := stdout.String()
	assert.Contains(t, out, "\tINFO\t")
	assert.Contains(t, out, "服务已启动")
	assert.Contains(t, out, `"addr": ":8080"`)
	assert.Contains(t, out, "1.5ms")
	assert.NotContains(t, out, "调试信息不输出")
	assert.NotContains(t, out, "\x1b[")
	assert.False(t, json.Valid([]byte(strings.TrimSpace(out))), "stdout 应输出终端格式而非 JSON")
}

func TestNew_Stdout与File分别采用终端格式与JSON格式(t *testing.T) {
	var stdout bytes.Buffer
	logFile := filepath.Join(t.TempDir(), "nested", "delens.log")
	color := true

	logger, closeFn, err := logging.New(logging.Config{
		Level:       "debug",
		File:        logFile,
		Rotation:    true,
		MaxSize:     10,
		MaxAge:      7,
		MaxBackups:  3,
		Compress:    true,
		Stdout:      &stdout,
		ColorStdout: &color,
	})
	require.NoError(t, err)
	defer func() { require.NoError(t, closeFn()) }()

	logger.Warn("配置告警", zap.String("key", "DELENS_FOO"), zap.Duration("cost", 250*time.Millisecond))
	_ = logger.Sync()
	require.NoError(t, closeFn())

	// stdout 使用终端格式（带 ANSI 颜色）。
	termOut := stdout.String()
	assert.Contains(t, termOut, "\x1b[")
	assert.Contains(t, termOut, "WARN")
	assert.Contains(t, termOut, "配置告警")
	assert.Contains(t, termOut, "250ms")

	// file 使用纯净 JSON 格式（无 ANSI 颜色）。
	raw, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "\x1b[")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(raw), &entry))
	assert.Equal(t, "WARN", entry["level"])
	assert.Equal(t, "配置告警", entry["msg"])
	assert.Equal(t, "DELENS_FOO", entry["key"])
	assert.NotEmpty(t, entry["ts"])
	assert.NotEmpty(t, entry["caller"])
	assert.InDelta(t, 0.25, entry["cost"], 1e-6)
}

func TestNew_日志文件按大小轮转并压缩归档(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "delens.log")
	var stdout bytes.Buffer

	logger, closeFn, err := logging.New(logging.Config{
		Level:      "info",
		File:       logFile,
		Rotation:   true,
		MaxSize:    1, // 1 MiB 触发轮转
		MaxAge:     7,
		MaxBackups: 2,
		Compress:   true,
		Stdout:     &stdout,
	})
	require.NoError(t, err)
	defer func() { _ = closeFn() }()

	payload := strings.Repeat("x", 4096)
	for range 320 {
		logger.Info("压测日志条目", zap.String("payload", payload))
	}
	_ = logger.Sync()
	require.NoError(t, closeFn())

	// lumberjack 压缩归档在后台 goroutine 执行，等待至少一个 .gz 文件完整落盘且可解压。
	var gzFiles []string
	var decompressed []byte
	require.Eventually(t, func() bool {
		matches, err := filepath.Glob(filepath.Join(dir, "*.gz"))
		if err != nil || len(matches) == 0 {
			return false
		}
		f, err := os.Open(matches[0])
		if err != nil {
			return false
		}
		defer f.Close()
		gr, err := gzip.NewReader(f)
		if err != nil {
			return false
		}
		defer gr.Close()
		data, err := io.ReadAll(gr)
		if err != nil || len(data) == 0 {
			return false
		}
		gzFiles = matches
		decompressed = data
		return true
	}, 5*time.Second, 20*time.Millisecond, "应生成可解压的 gzip 压缩归档日志")

	assert.LessOrEqual(t, len(gzFiles), 2, "归档数量不应超过 MaxBackups")
	lines := strings.Split(strings.TrimSpace(string(decompressed)), "\n")
	require.NotEmpty(t, lines)
	assert.True(t, json.Valid([]byte(lines[0])), "归档日志内容应保持 JSON 格式")
}

func TestNew_关闭轮转时直接追加写入文件(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "plain", "delens.log")
	var stdout bytes.Buffer

	logger, closeFn, err := logging.New(logging.Config{
		Level:    "info",
		File:     logFile,
		Rotation: false,
		Stdout:   &stdout,
	})
	require.NoError(t, err)

	logger.Info("普通文件日志")
	require.NoError(t, closeFn())

	raw, err := os.ReadFile(logFile)
	require.NoError(t, err)
	var entry map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(raw), &entry))
	assert.Equal(t, "普通文件日志", entry["msg"])
}

func TestNew_日志级别非法时返回中文错误(t *testing.T) {
	_, _, err := logging.New(logging.Config{Level: "loud"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "日志级别无效")
}
