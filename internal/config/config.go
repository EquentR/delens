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

	// Warnings 记录加载过程中的非致命问题，例如未知的 DELENS_* 键。
	Warnings []string
}

const envPrefix = "DELENS_"

// 已识别的环境变量键。新增配置项时必须同时登记于此，否则会被当作未知键告警。
var knownKeys = map[string]struct{}{
	"DELENS_LISTEN_ADDR":       {},
	"DELENS_LOG_LEVEL":         {},
	"DELENS_MAX_REQUEST_BYTES": {},
	"DELENS_SHUTDOWN_TIMEOUT":  {},
	"DELENS_EXTRACT_MAX_DEPTH": {},
	"DELENS_EXTRACT_MAX_BYTES": {},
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
	if v, ok := env["DELENS_MAX_REQUEST_BYTES"]; ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return fmt.Errorf("DELENS_MAX_REQUEST_BYTES 不是有效整数：%q", v)
		}
		cfg.MaxRequestBytes = n
	}
	if v, ok := env["DELENS_SHUTDOWN_TIMEOUT"]; ok {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("DELENS_SHUTDOWN_TIMEOUT 不是有效时长（例如 15s）：%q", v)
		}
		cfg.ShutdownTimeout = d
	}
	if v, ok := env["DELENS_EXTRACT_MAX_DEPTH"]; ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("DELENS_EXTRACT_MAX_DEPTH 不是有效整数：%q", v)
		}
		cfg.ExtractMaxDepth = n
	}
	if v, ok := env["DELENS_EXTRACT_MAX_BYTES"]; ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("DELENS_EXTRACT_MAX_BYTES 不是有效整数：%q", v)
		}
		cfg.ExtractMaxBytes = n
	}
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
	return errors.Join(errs...)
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
