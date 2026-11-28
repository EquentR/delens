// 命令 server 是 DeLens 网关的入口。
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/webui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], environ(), os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func environ() map[string]string {
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

// run 解析子命令并执行。第一个不以 "-" 开头的参数是子命令，缺省为 serve。
func run(ctx context.Context, args []string, env map[string]string, stderr io.Writer) error {
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}

	switch cmd {
	case "serve":
		return serve(ctx, args, env, stderr)
	default:
		return fmt.Errorf("未知子命令 %q（可用：serve）", cmd)
	}
}

func serve(ctx context.Context, args []string, env map[string]string, stderr io.Writer) error {
	cfg, err := config.Load(env, args)
	if err != nil {
		return err
	}

	logger, err := newLogger(cfg.LogLevel)
	if err != nil {
		return err
	}
	defer func() { _ = logger.Sync() }()
	for _, w := range cfg.Warnings {
		logger.Warn(w)
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", cfg.ListenAddr, err)
	}
	logger.Info("DeLens 已启动", zap.String("addr", ln.Addr().String()))

	h := server.New(cfg, server.Deps{Logger: logger, Static: webui.Handler()})
	if err := server.Serve(ctx, ln, h, cfg.ShutdownTimeout); err != nil {
		return err
	}
	logger.Info("DeLens 已退出")
	return nil
}

func newLogger(level string) (*zap.Logger, error) {
	var lvl zapcore.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("日志级别无效 %q：%w", level, err)
	}
	zc := zap.NewProductionConfig()
	zc.Level = zap.NewAtomicLevelAt(lvl)
	zc.OutputPaths = []string{"stderr"}
	return zc.Build()
}
