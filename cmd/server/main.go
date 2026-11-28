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

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/webui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], environ(), os.Stdout, os.Stderr); err != nil {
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
func run(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) error {
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}

	switch cmd {
	case "serve":
		return serve(ctx, args, env, stderr)
	case "migrate":
		return migrate(ctx, args, env, stderr)
	case "config":
		return configCmd(ctx, args, env, stdout, stderr)
	default:
		return fmt.Errorf("未知子命令 %q（可用：serve、migrate、config）", cmd)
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
	var authSvc *auth.InitService
	if cfg.DatabaseURL != "" {
		// 应用密钥缺失或格式错误时启动失败（ADR-0003 附录 B.2）。在连接数据库之前检查。
		authSettings, err := auth.SettingsFromEnv(env)
		if err != nil {
			return err
		}
		st, err := store.Open(ctx, store.Config{DatabaseURL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns})
		if err != nil {
			return err
		}
		defer st.Close()
		checks = append(checks, server.ReadyCheck{Name: "database", Check: st.Ping})

		// OIDC 初始化：库中已有配置但无法解密时启动失败；未激活时签发并打印一次性初始化令牌。
		crypto, err := auth.NewCrypto(authSettings.AppKey)
		if err != nil {
			return err
		}
		authSvc, err = auth.NewInitService(auth.Options{
			Store: st, Crypto: crypto, Logger: logger,
			AllowInsecureLoopback: authSettings.AllowInsecureLoopback,
		})
		if err != nil {
			return err
		}
		if authSettings.AllowInsecureLoopback {
			logger.Warn("已放宽 OIDC HTTPS 要求（" + auth.DevAllowHTTPIssuerEnv + "），仅限本机开发使用")
		}
		if err := authSvc.Bootstrap(ctx); err != nil {
			return fmt.Errorf("初始化 OIDC 失败（数据库是否已执行 migrate？）：%w", err)
		}

		// 配置热更新：监听数据库通知并维护快照（规则、自定义分类、问题档案）；无首个有效快照时 readyz 返回 503。
		// 网关（TASK-18）通过 holder 取得快照，无快照时必须拒绝请求而不是放行。
		holder := &snapshot.Holder{}
		rl, err := reload.New(reload.Options{
			Source: storeSource{store.NewConfigStore(st)},
			Holder: holder,
			Dial: func(ctx context.Context) (reload.Conn, error) {
				c, err := st.DialNotify(ctx, store.RulesChannel)
				if err != nil {
					return nil, err
				}
				return c, nil
			},
			Logger:            logger,
			ReconcileInterval: cfg.RulesReconcileInterval,
		})
		if err != nil {
			return err
		}
		reloadCtx, stopReload := context.WithCancel(ctx)
		reloadDone := make(chan struct{})
		go func() {
			defer close(reloadDone)
			_ = rl.Run(reloadCtx)
		}()
		defer func() {
			stopReload()
			<-reloadDone
		}()
		checks = append(checks, server.ReadyCheck{Name: "rules_snapshot", Check: rl.Ready})
	} else {
		logger.Warn("未配置 DELENS_DATABASE_URL，数据库相关功能不可用")
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", cfg.ListenAddr, err)
	}
	logger.Info("DeLens 已启动", zap.String("addr", ln.Addr().String()))

	h := server.New(cfg, server.Deps{Logger: logger, Static: webui.Handler(), ReadinessChecks: checks, Auth: authSvc})
	if err := server.Serve(ctx, ln, h, cfg.ShutdownTimeout); err != nil {
		return err
	}
	logger.Info("DeLens 已退出")
	return nil
}

// storeSource 把 store.ConfigStore 适配为 reload.Source。reload 不得 import store（包依赖方向），
// 适配放在装配处。
type storeSource struct{ cs *store.ConfigStore }

func (s storeSource) Load(ctx context.Context) (reload.Loaded, error) {
	st, err := s.cs.Load(ctx)
	if err != nil {
		return reload.Loaded{}, err
	}
	return reload.Loaded{
		Version:  st.Version,
		Input:    snapshot.Input{Rules: st.Config.Rules, Categories: st.Config.Categories, Profiles: st.Config.Profiles},
		Warnings: st.Warnings,
	}, nil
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
