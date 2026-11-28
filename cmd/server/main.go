// 命令 server 是 DeLens 网关的入口。
package main

import (
	"context"
	"errors"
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
	"github.com/EquentR/delens/internal/store"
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
	case "migrate":
		return migrate(ctx, args, env, stderr)
	default:
		return fmt.Errorf("未知子命令 %q（可用：serve、migrate）", cmd)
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

	var checks []server.ReadyCheck
	if cfg.DatabaseURL != "" {
		st, err := store.Open(ctx, store.Config{DatabaseURL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns})
		if err != nil {
			return err
		}
		defer st.Close()
		checks = append(checks, server.ReadyCheck{Name: "database", Check: st.Ping})
	} else {
		logger.Warn("未配置 DELENS_DATABASE_URL，数据库相关功能不可用")
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", cfg.ListenAddr, err)
	}
	logger.Info("DeLens 已启动", zap.String("addr", ln.Addr().String()))

	h := server.New(cfg, server.Deps{Logger: logger, Static: webui.Handler(), ReadinessChecks: checks})
	if err := server.Serve(ctx, ln, h, cfg.ShutdownTimeout); err != nil {
		return err
	}
	logger.Info("DeLens 已退出")
	return nil
}

// migrate 执行数据库迁移：up（默认）、down（回滚一步）、status。
func migrate(ctx context.Context, args []string, env map[string]string, stderr io.Writer) error {
	action := "up"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	switch action {
	case "up", "down", "status":
	default:
		return fmt.Errorf("未知迁移动作 %q（可用：up、down、status）", action)
	}

	cfg, err := config.Load(env, args)
	if err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("执行迁移需要配置 DELENS_DATABASE_URL")
	}
	st, err := store.Open(ctx, store.Config{DatabaseURL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns})
	if err != nil {
		return err
	}
	defer st.Close()

	switch action {
	case "up":
		if err := store.MigrateUp(ctx, st); err != nil {
			return err
		}
		fmt.Fprintln(stderr, "迁移完成")
	case "down":
		if err := store.MigrateDown(ctx, st); err != nil {
			return err
		}
		fmt.Fprintln(stderr, "已回滚最近一次迁移")
	case "status":
		list, err := store.MigrateStatus(ctx, st)
		if err != nil {
			return err
		}
		for _, m := range list {
			state := "未应用"
			if m.Applied {
				state = "已应用"
			}
			fmt.Fprintf(stderr, "%05d  %s  %s\n", m.Version, state, m.Name)
		}
	}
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
