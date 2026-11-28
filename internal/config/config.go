// Package config 加载 DeLens 的运行配置。
//
// 配置只来自环境变量与命令行标志，命令行优先。OIDC 配置不属于本包：它只能通过
// 初始化界面写入数据库，因此配置结构不含任何 OIDC 字段，且拒绝 DELENS_OIDC_* 环境变量。
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config 是服务运行配置。
type Config struct {
	// ListenAddr 是 HTTP 监听地址（DELENS_LISTEN_ADDR，默认 ":8080"）。
	ListenAddr string
	// LogLevel 是日志级别：debug、info、warn、error（DELENS_LOG_LEVEL，默认 "info"）。
	LogLevel string
	// MaxRequestBytes 是请求体大小上限，单位字节（DELENS_MAX_REQUEST_BYTES，默认 1 MiB）。
	MaxRequestBytes int64
	// ShutdownTimeout 是优雅退出等待在途请求的最长时间（DELENS_SHUTDOWN_TIMEOUT，默认 15s）。
	ShutdownTimeout time.Duration
	// ExtractMaxDepth 是载荷抽取的最大递归深度（DELENS_EXTRACT_MAX_DEPTH，默认 16）。
	ExtractMaxDepth int
	// ExtractMaxBytes 是载荷抽取的最大扫描字节数（DELENS_EXTRACT_MAX_BYTES，默认 64 KiB）。
	ExtractMaxBytes int
	// DatabaseURL 是 PostgreSQL 连接串（DELENS_DATABASE_URL，默认空）。其中的密码不得写入日志。
	DatabaseURL string
	// DBMaxConns 是 GORM 连接池最大连接数（DELENS_DB_MAX_CONNS，默认 10）。
	DBMaxConns int
	// DBConnBudget 是允许占用的数据库连接总预算（DELENS_DB_CONN_BUDGET，默认 20）。
	// DBMaxConns 加上监听专用连接（DBListenConns）不得超过它。
	DBConnBudget int
	// RulesReconcileInterval 是规则快照周期对账的间隔（DELENS_RULES_RECONCILE_INTERVAL，默认 1m）。
	// 通知丢失（例如断线期间）时，对账重载作为兜底，使快照最终与数据库一致。
	RulesReconcileInterval time.Duration
	// UpstreamSystemOneURL 是 System One 决策上游的完整请求地址（DELENS_UPSTREAM_SYSTEMONE_URL，默认空）。
	// 阶段一每个调用协议一个上游端点，上游协议与调用协议一致（OD-07）；为空表示该协议未配置上游。
	// 地址不得内嵌凭证，凭证只来自环境变量（见 internal/upstream）。
	UpstreamSystemOneURL string
	// UpstreamDecisionsURL 是 Decisions 决策上游的完整请求地址（DELENS_UPSTREAM_DECISIONS_URL，默认空）。
	UpstreamDecisionsURL string
	// UpstreamTimeout 是单次上游请求（含读取响应体）的总超时（DELENS_UPSTREAM_TIMEOUT，默认 30s，
	// 为实现选择，未经上游核实）。
	UpstreamTimeout time.Duration
	// UpstreamMaxResponseBytes 是上游响应体大小上限，单位字节
	// （DELENS_UPSTREAM_MAX_RESPONSE_BYTES，默认 4 MiB，为实现选择，未经上游核实）。
	UpstreamMaxResponseBytes int64

	// Warnings 记录加载过程中的非致命问题，例如未知的 DELENS_* 键。
	Warnings []string
}

const envPrefix = "DELENS_"

// DBListenConns 是为 LISTEN/NOTIFY 预留的专用 pgx 连接数（ADR-0006：不占用 GORM 池）。
const DBListenConns = 1

// 已识别的环境变量键。新增配置项时必须同时登记于此，否则会被当作未知键告警。
var knownKeys = map[string]struct{}{
	"DELENS_LISTEN_ADDR":       {},
	"DELENS_LOG_LEVEL":         {},
	"DELENS_MAX_REQUEST_BYTES": {},
	"DELENS_SHUTDOWN_TIMEOUT":  {},
	"DELENS_EXTRACT_MAX_DEPTH": {},
	"DELENS_EXTRACT_MAX_BYTES": {},
	"DELENS_DATABASE_URL":      {},
	"DELENS_DB_MAX_CONNS":      {},
	"DELENS_DB_CONN_BUDGET":    {},

	// 由 internal/auth 直接从环境读取，不进入 Config（Config 不含密钥与 OIDC 字段）。
	"DELENS_APP_KEY":               {},
	"DELENS_DEV_ALLOW_HTTP_ISSUER": {},

	"DELENS_RULES_RECONCILE_INTERVAL": {},

	"DELENS_UPSTREAM_SYSTEMONE_URL":      {},
	"DELENS_UPSTREAM_DECISIONS_URL":      {},
	"DELENS_UPSTREAM_TIMEOUT":            {},
	"DELENS_UPSTREAM_MAX_RESPONSE_BYTES": {},

	// 上游凭证由 internal/upstream 直接从环境读取，不进入 Config（Config 不含密钥）。
	"DELENS_UPSTREAM_SYSTEMONE_API_KEY": {},
	"DELENS_UPSTREAM_DECISIONS_API_KEY": {},
}

var validLogLevels = map[string]struct{}{"debug": {}, "info": {}, "warn": {}, "error": {}}

func defaults() Config {
	return Config{
		ListenAddr:      ":8080",
		LogLevel:        "info",
		MaxRequestBytes: 1 << 20,
		ShutdownTimeout: 15 * time.Second,
		ExtractMaxDepth: 16,
		ExtractMaxBytes: 64 * 1024,
		DBMaxConns:      10,
		DBConnBudget:    20,

		RulesReconcileInterval: time.Minute,

		UpstreamTimeout:          30 * time.Second,
		UpstreamMaxResponseBytes: 4 << 20,
	}
}

// Load 从环境变量映射与命令行参数加载配置。命令行标志优先于环境变量。
func Load(env map[string]string, args []string) (Config, error) {
	if err := rejectOIDC(env); err != nil {
		return Config{}, err
	}

	cfg := defaults()
	if err := applyEnv(&cfg, env); err != nil {
		return Config{}, err
	}
	if err := applyFlags(&cfg, args); err != nil {
		return Config{}, err
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}

	cfg.Warnings = unknownKeyWarnings(env)
	return cfg, nil
}

func rejectOIDC(env map[string]string) error {
	var bad []string
	for k := range env {
		if strings.HasPrefix(k, envPrefix+"OIDC_") {
			bad = append(bad, k)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("不允许通过环境变量配置 OIDC（%s）：OIDC 配置只能通过初始化界面写入数据库", strings.Join(bad, "、"))
}

func applyEnv(cfg *Config, env map[string]string) error {
	if v, ok := env["DELENS_LISTEN_ADDR"]; ok {
		cfg.ListenAddr = v
	}
	if v, ok := env["DELENS_LOG_LEVEL"]; ok {
		cfg.LogLevel = v
	}
	if v, ok := env["DELENS_DATABASE_URL"]; ok {
		cfg.DatabaseURL = strings.TrimSpace(v)
	}
	if v, ok := env["DELENS_UPSTREAM_SYSTEMONE_URL"]; ok {
		cfg.UpstreamSystemOneURL = strings.TrimSpace(v)
	}
	if v, ok := env["DELENS_UPSTREAM_DECISIONS_URL"]; ok {
		cfg.UpstreamDecisionsURL = strings.TrimSpace(v)
	}

	return errors.Join(
		parseInt(env, "DELENS_MAX_REQUEST_BYTES", &cfg.MaxRequestBytes),
		parseDuration(env, "DELENS_SHUTDOWN_TIMEOUT", &cfg.ShutdownTimeout),
		parseInt(env, "DELENS_EXTRACT_MAX_DEPTH", &cfg.ExtractMaxDepth),
		parseInt(env, "DELENS_EXTRACT_MAX_BYTES", &cfg.ExtractMaxBytes),
		parseInt(env, "DELENS_DB_MAX_CONNS", &cfg.DBMaxConns),
		parseInt(env, "DELENS_DB_CONN_BUDGET", &cfg.DBConnBudget),
		parseDuration(env, "DELENS_RULES_RECONCILE_INTERVAL", &cfg.RulesReconcileInterval),
		parseDuration(env, "DELENS_UPSTREAM_TIMEOUT", &cfg.UpstreamTimeout),
		parseInt(env, "DELENS_UPSTREAM_MAX_RESPONSE_BYTES", &cfg.UpstreamMaxResponseBytes),
	)
}

// parseInt 在环境变量存在时把它解析为整数写入 dst；不存在时保持 dst 不变。
func parseInt[T ~int | ~int64](env map[string]string, key string, dst *T) error {
	v, ok := env[key]
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return fmt.Errorf("%s 不是有效整数：%q", key, v)
	}
	*dst = T(n)
	return nil
}

// parseDuration 在环境变量存在时把它解析为时长写入 dst；不存在时保持 dst 不变。
func parseDuration(env map[string]string, key string, dst *time.Duration) error {
	v, ok := env[key]
	if !ok {
		return nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return fmt.Errorf("%s 不是有效时长（例如 15s）：%q", key, v)
	}
	*dst = d
	return nil
}
func applyFlags(cfg *Config, args []string) error {
	fs := flag.NewFlagSet("delens", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", "", "HTTP 监听地址，覆盖 DELENS_LISTEN_ADDR")
	logLevel := fs.String("log-level", "", "日志级别，覆盖 DELENS_LOG_LEVEL")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("命令行参数错误：%w", err)
	}
	if *listen != "" {
		cfg.ListenAddr = *listen
	}
	if *logLevel != "" {
		cfg.LogLevel = *logLevel
	}
	return nil
}

func validate(cfg Config) error {
	var errs []error
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		errs = append(errs, errors.New("DELENS_LISTEN_ADDR 不能为空"))
	}
	if _, ok := validLogLevels[cfg.LogLevel]; !ok {
		errs = append(errs, fmt.Errorf("DELENS_LOG_LEVEL 必须是 debug、info、warn、error 之一：%q", cfg.LogLevel))
	}
	if cfg.MaxRequestBytes <= 0 {
		errs = append(errs, errors.New("DELENS_MAX_REQUEST_BYTES 必须为正数"))
	}
	if cfg.ShutdownTimeout <= 0 {
		errs = append(errs, errors.New("DELENS_SHUTDOWN_TIMEOUT 必须为正时长"))
	}
	if cfg.ExtractMaxDepth <= 0 {
		errs = append(errs, errors.New("DELENS_EXTRACT_MAX_DEPTH 必须为正数"))
	}
	if cfg.ExtractMaxBytes <= 0 {
		errs = append(errs, errors.New("DELENS_EXTRACT_MAX_BYTES 必须为正数"))
	}
	if cfg.DatabaseURL != "" {
		// 不在错误中回显连接串，避免泄漏其中的密码。
		if u, err := url.Parse(cfg.DatabaseURL); err != nil {
			errs = append(errs, errors.New("DELENS_DATABASE_URL 不是有效的 URL"))
		} else if u.Scheme != "postgres" && u.Scheme != "postgresql" {
			errs = append(errs, errors.New("DELENS_DATABASE_URL 必须以 postgres:// 或 postgresql:// 开头"))
		}
	}
	errs = append(errs,
		validateUpstreamURL("DELENS_UPSTREAM_SYSTEMONE_URL", cfg.UpstreamSystemOneURL),
		validateUpstreamURL("DELENS_UPSTREAM_DECISIONS_URL", cfg.UpstreamDecisionsURL),
	)
	if cfg.UpstreamTimeout <= 0 {
		errs = append(errs, errors.New("DELENS_UPSTREAM_TIMEOUT 必须为正时长"))
	}
	if cfg.UpstreamMaxResponseBytes <= 0 {
		errs = append(errs, errors.New("DELENS_UPSTREAM_MAX_RESPONSE_BYTES 必须为正数"))
	}
	if cfg.RulesReconcileInterval <= 0 {
		errs = append(errs, errors.New("DELENS_RULES_RECONCILE_INTERVAL 必须为正时长"))
	}
	if cfg.DBMaxConns <= 0 {
		errs = append(errs, errors.New("DELENS_DB_MAX_CONNS 必须为正数"))
	}
	if cfg.DBConnBudget <= 0 {
		errs = append(errs, errors.New("DELENS_DB_CONN_BUDGET 必须为正数"))
	} else if cfg.DBMaxConns > 0 && cfg.DBMaxConns+DBListenConns > cfg.DBConnBudget {
		errs = append(errs, fmt.Errorf(
			"DELENS_DB_MAX_CONNS（%d）加上监听专用连接（%d）超过了 DELENS_DB_CONN_BUDGET（%d），请调大预算或减小连接池",
			cfg.DBMaxConns, DBListenConns, cfg.DBConnBudget))
	}
	return errors.Join(errs...)
}

// validateUpstreamURL 校验上游地址：空表示未配置；非空必须是带主机的 http(s) 地址且不含内嵌凭证。
// 错误信息不回显取值，避免泄漏其中可能误写的凭证。
func validateUpstreamURL(key, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s 必须是带主机的 http:// 或 https:// 地址", key)
	}
	if u.User != nil {
		return fmt.Errorf("%s 不得内嵌用户名或密码：上游凭证只能通过环境变量提供", key)
	}
	return nil
}

func unknownKeyWarnings(env map[string]string) []string {
	var warnings []string
	for k := range env {
		if !strings.HasPrefix(k, envPrefix) {
			continue
		}
		if _, ok := knownKeys[k]; !ok {
			warnings = append(warnings, fmt.Sprintf("忽略未知配置项 %s", k))
		}
	}
	sort.Strings(warnings)
	return warnings
}
