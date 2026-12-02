// 命令 server 是 DeLens 网关的入口。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/logging"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/secrets"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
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
		return serve(ctx, args, env, stdout, stderr)
	case "migrate":
		return migrate(ctx, args, env, stderr)
	case "config":
		return configCmd(ctx, args, env, stdout, stderr)
	default:
		return fmt.Errorf("未知子命令 %q（可用：serve、migrate、config）", cmd)
	}
}

func serve(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) error {
	cfg, sec, err := config.LoadWithSecrets(env, args)
	if err != nil {
		return err
	}
	// 机密合并（环境变量优先于 YAML）在装配层显式完成，合并结果显式传递给
	// auth（应用密钥）、upstream resolver（上游凭证）——不以环境变量形式回注（阶段 3 配置归一）。
	merged := config.MergeSecrets(sec, env)

	logger, closeLog, err := logging.New(logging.Config{
		Level:      cfg.LogLevel,
		File:       cfg.LogFile,
		Rotation:   cfg.LogRotation,
		MaxSize:    cfg.LogMaxSize,
		MaxAge:     cfg.LogMaxAge,
		MaxBackups: cfg.LogMaxBackups,
		Compress:   cfg.LogCompress,
		Stdout:     stdout,
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = logger.Sync()
		_ = closeLog()
	}()
	for _, w := range cfg.Warnings {
		logger.Warn(w)
	}

	// --- 插件注册表（始终创建）---
	// 两个协议插件共用一个 fixture 注册表，避免 fixture id 冲突。
	fixReg := fixture.NewRegistry()
	reg := adapter.NewRegistry()
	_ = reg.Register(systemone.New(systemone.Deps{Registry: fixReg}))
	_ = reg.Register(decisions.New(decisions.Deps{Registry: fixReg}))

	// --- 快照持有者（始终创建；无数据库时始终为空快照，网关返回 503）---
	holder := &snapshot.Holder{}

	// --- 审计写入器占位（有数据库时替换为 GORM 写入器）---
	var auditRecorder audit.Recorder = audit.DiscardRecorder{}
	var auditWriter *audit.Writer
	var questionObserver router.QuestionObserver
	var payloadCapturer router.PayloadCapturer

	var checks []server.ReadyCheck
	var authSvc *auth.InitService
	var adminAPI *adminapi.API
	var keyStore *store.APIKeyStore

	// 上游动态客户端：端点可热更新（数据库配置变更时经通知通道刷新）。
	dynUpstream := upstream.NewDynamic(cfg.UpstreamTimeout, cfg.UpstreamMaxResponseBytes, logger)

	if cfg.DatabaseURL != "" {
		// 应用密钥缺失或格式错误时启动失败（ADR-0003 附录 B.2）。在连接数据库之前检查。
		authSettings, err := auth.ParseSettings(merged.AppKey, merged.DevAllowHTTPIssuer, merged.DevInsecureCookie)
		if err != nil {
			return err
		}
		st, err := store.Open(ctx, store.Config{DatabaseURL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns})
		if err != nil {
			return err
		}
		defer st.Close()
		checks = append(checks, server.ReadyCheck{Name: "database", Check: st.Ping})

		// 启动即迁移：goose 的 Up 幂等（已最新时无操作），多实例同时启动时在版本表锁上排队。
		// 迁移失败使启动失败——表结构与应用版本不匹配时宁可快速失败，也不半初始化运行。
		if err := store.MigrateUp(ctx, st); err != nil {
			return fmt.Errorf("启动迁移失败：%w", err)
		}
		logger.Info("数据库迁移已确认到最新版本")

		// OIDC 初始化：库中已有配置但无法解密时启动失败；未激活时签发并打印一次性初始化令牌。
		crypto, err := auth.NewCrypto(authSettings.AppKey)
		if err != nil {
			return err
		}
		authSvc, err = auth.NewInitService(auth.Options{
			Store: st, Crypto: crypto, Logger: logger,
			AllowInsecureLoopback: authSettings.AllowInsecureLoopback,
			AllowInsecureCookie:   authSettings.AllowInsecureCookie,
		})
		if err != nil {
			return err
		}
		if authSettings.AllowInsecureLoopback {
			logger.Warn("已放宽 OIDC HTTPS 要求（" + auth.DevAllowHTTPIssuerEnv + "），仅限本机开发使用")
		}
		if authSettings.AllowInsecureCookie {
			logger.Warn("已关闭会话 Cookie Secure 要求（" + auth.DevInsecureCookieEnv + "），仅限开发/内网 HTTP 调试使用，生产环境请勿开启")
		}
		if err := authSvc.Bootstrap(ctx); err != nil {
			return fmt.Errorf("初始化 OIDC 失败：%w", err)
		}

		// 上游配置仓库与解析器（env 优先于 DB）。
		secCipher, err := secrets.New(authSettings.AppKey)
		if err != nil {
			return err
		}
		upStore := store.NewUpstreamStore(st, secCipher)
		// env 端点在启动时固化一次（含规范化与合并后凭证），resolver 不再读环境变量。
		resolver := adminapi.NewEnvUpstreamResolver(upStore, buildEndpoints(cfg, merged), cfg.UpstreamTimeout)
		keyStore = store.NewAPIKeyStore(st)

		// 初始上游端点（env + DB）注入动态客户端。
		if eps, err := resolver.Endpoints(ctx); err == nil {
			dynUpstream.Update(eps)
		} else {
			logger.Warn("初始上游配置读取失败，上游调用将按未配置降级", zap.Error(err))
		}

		// 配置热更新：监听数据库通知并维护快照（规则、自定义分类、问题档案）；无首个有效快照时 readyz 返回 503。
		// 网关通过 holder 取得快照，无快照时必须拒绝请求而不是放行。
		rl, err := reload.New(reload.Options{
			Source: reload.NewStoreSource(store.NewConfigStore(st)),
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
			// 上游配置共用同一通知通道与版本计数：快照成功重载后刷新上游端点。
			AfterReload: func(ctx context.Context) {
				eps, err := resolver.Endpoints(ctx)
				if err != nil {
					logger.Warn("刷新上游配置失败，保持当前上游客户端", zap.Error(err))
					return
				}
				dynUpstream.Update(eps)
			},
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

		// 调用方目标题异步观测器（零阻塞去重节流落库，ADR-0010）。
		obsStore := store.NewObservedQuestionStore(st)
		obs := store.NewQuestionObserver(obsStore, store.ObserverOptions{Logger: logger})
		questionObserver = obs
		defer func() {
			drainCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout/3)
			defer cancel()
			if err := obs.Close(drainCtx); err != nil {
				logger.Warn("目标题观测队列未完全排空", zap.Error(err))
			}
		}()

		// 触发阈值请求体异步留存器（仅当全局开关 capture_triggered_payload 开启且分类触发时落库）。
		capturer := store.NewPayloadCapturer(st, logger)
		payloadCapturer = capturer
		defer capturer.Close()

		// 应用密钥由 auth.SettingsFromEnv 统一解析（缺失或格式错误时上面已启动失败），
		// 这里直接复用其字节形式，不再重复解码。
		// 管理控制台 API。
		adminAPI = adminapi.New(adminapi.Deps{
			Auth:          authSvc,
			Keys:          keyStore,
			Upstream:      upStore,
			Resolver:      resolver,
			Rules:         store.NewRuleStore(st),
			Categories:    store.NewCategoryStore(st),
			Profiles:      store.NewProfileStore(st),
			Config:        store.NewConfigStore(st),
			Settings:      store.NewSettingsStore(st),
			Observed:      obsStore,
			ObservedCache: obs,
			Audit:         store.NewAuditStore(st),
			Status:        snapshotStatus{holder: holder},
			AppKey:        authSettings.AppKey,
			Logger:        logger,
		})

		// 审计 GORM 写入器：批量写入 audit_events 表。
		// 关闭时排空队列（优雅退出期间）：超时用 cfg.ShutdownTimeout 的 1/3。
		gormSink := audit.NewGormSink(st.DB)
		auditWriter = audit.NewWriter(gormSink, audit.DefaultConfig(), audit.Options{Logger: logger})
		auditRecorder = auditWriter
		defer func() {
			drainCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout/3)
			defer cancel()
			if err := auditWriter.Close(drainCtx); err != nil {
				logger.Warn("审计队列未完全排空", zap.Error(err))
			}
		}()
	} else {
		logger.Warn("未配置 DELENS_DATABASE_URL，数据库相关功能不可用（网关始终返回 503，审计不写入）")
		// 无数据库时上游只能来自环境变量：注入静态端点。
		dynUpstream.Update(buildEndpoints(cfg, merged))
	}

	// --- 构建决策 API 网关 ---
	var gwUpstream router.Upstream = dynUpstream
	gw, err := gateway.New(gateway.Deps{
		Registry:        reg,
		Snapshots:       holder,
		Upstream:        gwUpstream,
		Recorder:        auditRecorder,
		Observer:        questionObserver,
		PayloadCapturer: payloadCapturer,
		MaxBodyBytes:    cfg.MaxRequestBytes,
		RouterCfg:       routerConfigFrom(cfg),
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("构建决策网关失败：%w", err)
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", cfg.ListenAddr, err)
	}
	logger.Info("DeLens 已启动", zap.String("addr", ln.Addr().String()))

	deps := server.Deps{
		Logger:          logger,
		Static:          webui.Handler(),
		ReadinessChecks: checks,
		Auth:            authSvc,
		Gateway:         gw,
	}
	// adminAPI 仅在配置了数据库时创建；避免把 typed nil 装入接口后判空失效。
	if adminAPI != nil {
		deps.Admin = adminAPI
	}
	// 调用方 API Key 鉴权包裹 /v1/*（ADR-0009）。无数据库时无法校验密钥，保持网关不可用状态即可。
	if keyStore != nil {
		deps.CallerKeyAuth = func(next http.Handler) http.Handler {
			return callerkey.Middleware(keyStore, func(err error) {
				logger.Error("调用方密钥校验失败", zap.Error(err))
			}, next)
		}
	}
	h := server.New(cfg, deps)
	if err := server.Serve(ctx, ln, h, cfg.ShutdownTimeout); err != nil {
		return err
	}
	logger.Info("DeLens 已退出")
	return nil
}

// routerConfigFrom 把服务配置映射到路由静态配置。
func routerConfigFrom(cfg config.Config) router.Config {
	return router.Config{
		MinLevel:        fixture.Level(cfg.FixturesMinLevel),
		DefaultPolicy:   router.Policy(cfg.DefaultDegradePolicy),
		ExtractMaxDepth: cfg.ExtractMaxDepth,
		ExtractMaxBytes: cfg.ExtractMaxBytes,
	}
}

// buildEndpoints 从 config 与合并后的机密构建上游端点映射。
// 未配置 URL 的协议不加入映射，以支持只配置部分协议的部署。
// URL 按完整地址语义规范化（仅去尾斜杠），凭证取合并结果（env 优先于 YAML）。
func buildEndpoints(cfg config.Config, merged config.MergedSecrets) map[domain.Protocol]upstream.Endpoint {
	eps := make(map[domain.Protocol]upstream.Endpoint)
	if cfg.UpstreamSystemOneURL != "" {
		eps[domain.ProtocolSystemOne] = upstream.Endpoint{
			URL:     upstream.EndpointURL(cfg.UpstreamSystemOneURL, domain.ProtocolSystemOne),
			APIKey:  upstream.NewSecret(merged.SystemOneAPIKey),
			Timeout: cfg.UpstreamTimeout,
		}
	}
	if cfg.UpstreamDecisionsURL != "" {
		eps[domain.ProtocolDecisions] = upstream.Endpoint{
			URL:     upstream.EndpointURL(cfg.UpstreamDecisionsURL, domain.ProtocolDecisions),
			APIKey:  upstream.NewSecret(merged.DecisionsAPIKey),
			Timeout: cfg.UpstreamTimeout,
		}
	}
	return eps
}

// snapshotStatus 用快照持有者为管理 API 提供配置生效状态。
// 被排除的非法配置项告警随快照携带（见 snapshot.Snapshot.Warnings），
// 在管理界面向管理员展示，避免"配置已保存但未生效"的静默失效。
type snapshotStatus struct {
	holder *snapshot.Holder
}

func (s snapshotStatus) SnapshotStatus(context.Context) (int64, time.Time, bool, []string) {
	snap := s.holder.Load()
	if snap == nil {
		return 0, time.Time{}, false, nil
	}
	return snap.Version, snap.BuiltAt, true, snap.Warnings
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
