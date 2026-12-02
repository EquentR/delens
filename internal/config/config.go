// Package config 加载 DeLens 的运行配置。
//
// 配置可来自 YAML 配置文件、环境变量与命令行标志，优先级：命令行标志 > 环境变量 > 配置文件 > 默认值。
// 配置文件路径通过命令行标志 --config 或环境变量 DELENS_CONFIG 指定（二者均不存在则不读文件）。
// OIDC 配置不属于本包：它只能通过初始化界面写入数据库，因此配置结构不含任何 OIDC 字段，
// 且拒绝 DELENS_OIDC_* 环境变量与 YAML 中的 oidc 配置。
package config

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config 是服务运行配置。
type Config struct {
	// ListenAddr 是 HTTP 监听地址（DELENS_LISTEN_ADDR，默认 ":8080"）。
	ListenAddr string
	// LogLevel 是日志级别：debug、info、warn、error（DELENS_LOG_LEVEL，默认 "info"）。
	LogLevel string
	// LogFile 是日志文件路径；为空时仅输出到 stdout（DELENS_LOG_FILE，默认空）。
	LogFile string
	// LogRotation 控制是否开启日志文件轮转（DELENS_LOG_ROTATION，默认 true）。
	LogRotation bool
	// LogMaxSize 是单个日志文件的最大体积，单位 MiB（DELENS_LOG_MAX_SIZE，默认 100）。
	LogMaxSize int
	// LogMaxAge 是旧日志文件的最大保留天数；0 表示不按天数清理（DELENS_LOG_MAX_AGE，默认 7）。
	LogMaxAge int
	// LogMaxBackups 是最多保留的旧日志文件数；0 表示不限制数量（DELENS_LOG_MAX_BACKUPS，默认 3）。
	LogMaxBackups int
	// LogCompress 控制是否对轮转后的旧日志进行 gzip 压缩归档（DELENS_LOG_COMPRESS，默认 true）。
	LogCompress bool
	// MaxRequestBytes 是请求体大小上限，单位字节（DELENS_MAX_REQUEST_BYTES，默认 16 MiB）。
	MaxRequestBytes int64
	// ShutdownTimeout 是优雅退出等待在途请求的最长时间（DELENS_SHUTDOWN_TIMEOUT，默认 15s）。
	ShutdownTimeout time.Duration
	// ExtractMaxDepth 是载荷抽取的最大递归深度（DELENS_EXTRACT_MAX_DEPTH，默认 16）。
	ExtractMaxDepth int
	// ExtractMaxBytes 是载荷抽取的最大扫描字节数（DELENS_EXTRACT_MAX_BYTES，默认 64 KiB）。
	ExtractMaxBytes int
	// FixturesMinLevel 是允许短路所需的最低 fixture 出处等级（DELENS_FIXTURES_MIN_LEVEL，默认 "doc-derived"）。
	FixturesMinLevel string
	// DefaultDegradePolicy 是无关联分类时的全局默认降级策略（DELENS_DEFAULT_DEGRADE_POLICY，默认 "open"）。
	DefaultDegradePolicy string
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
	"DELENS_CONFIG":                 {},
	"DELENS_LISTEN_ADDR":            {},
	"DELENS_LOG_LEVEL":              {},
	"DELENS_LOG_FILE":               {},
	"DELENS_LOG_ROTATION":           {},
	"DELENS_LOG_MAX_SIZE":           {},
	"DELENS_LOG_MAX_AGE":            {},
	"DELENS_LOG_MAX_BACKUPS":        {},
	"DELENS_LOG_COMPRESS":           {},
	"DELENS_MAX_REQUEST_BYTES":      {},
	"DELENS_SHUTDOWN_TIMEOUT":       {},
	"DELENS_EXTRACT_MAX_DEPTH":      {},
	"DELENS_EXTRACT_MAX_BYTES":      {},
	"DELENS_FIXTURES_MIN_LEVEL":     {},
	"DELENS_DEFAULT_DEGRADE_POLICY": {},
	"DELENS_DATABASE_URL":           {},
	"DELENS_DB_MAX_CONNS":           {},
	"DELENS_DB_CONN_BUDGET":         {},

	// 由 internal/auth 直接从环境读取（含 YAML 配置文件补齐），不进入 Config（Config 不含密钥与 OIDC 字段）。
	"DELENS_APP_KEY":               {},
	"DELENS_DEV_ALLOW_HTTP_ISSUER": {},
	"DELENS_DEV_INSECURE_COOKIE":   {},

	"DELENS_RULES_RECONCILE_INTERVAL": {},

	"DELENS_UPSTREAM_SYSTEMONE_URL":      {},
	"DELENS_UPSTREAM_DECISIONS_URL":      {},
	"DELENS_UPSTREAM_TIMEOUT":            {},
	"DELENS_UPSTREAM_MAX_RESPONSE_BYTES": {},

	// 上游凭证由 internal/upstream 直接从环境读取（含 YAML 配置文件补齐），不进入 Config（Config 不含密钥）。
	"DELENS_UPSTREAM_SYSTEMONE_API_KEY": {},
	"DELENS_UPSTREAM_DECISIONS_API_KEY": {},
}

var (
	validLogLevels       = map[string]struct{}{"debug": {}, "info": {}, "warn": {}, "error": {}}
	validFixtureLevels   = map[string]struct{}{"doc-derived": {}, "captured": {}}
	validDegradePolicies = map[string]struct{}{"open": {}, "close": {}}
)

func defaults() Config {
	return Config{
		ListenAddr:           ":8080",
		LogLevel:             "info",
		LogRotation:          true,
		LogMaxSize:           100,
		LogMaxAge:            7,
		LogMaxBackups:        3,
		LogCompress:          true,
		MaxRequestBytes:      16 << 20,
		ShutdownTimeout:      15 * time.Second,
		ExtractMaxDepth:      16,
		ExtractMaxBytes:      64 * 1024,
		FixturesMinLevel:     "doc-derived",
		DefaultDegradePolicy: "open",
		DBMaxConns:           10,
		DBConnBudget:         20,

		RulesReconcileInterval: time.Minute,

		UpstreamTimeout:          30 * time.Second,
		UpstreamMaxResponseBytes: 4 << 20,
	}
}

// Load 加载配置，合并顺序：默认值 → YAML 配置文件 → 环境变量 → 命令行标志（后者优先）。
// 配置文件路径取命令行 --config 或环境变量 DELENS_CONFIG，两者都未给出时不读文件；
// 显式指定但文件不存在时报错。等价于 LoadWithSecrets 并丢弃机密返回。
func Load(env map[string]string, args []string) (Config, error) {
	cfg, _, err := LoadWithSecrets(env, args)
	return cfg, err
}

// Secrets 是来自 YAML 配置文件的机密取值。它们不进入 Config（配置结构不得含密钥字段），
// 与对应环境变量的处理保持一致；环境变量存在时优先于配置文件。
type Secrets struct {
	// AppKey 是 base64 编码的 32 字节应用密钥（对应 DELENS_APP_KEY）。
	AppKey string
	// SystemOneAPIKey 与 DecisionsAPIKey 是上游凭证（对应 DELENS_UPSTREAM_*_API_KEY）。
	SystemOneAPIKey string
	DecisionsAPIKey string
	// DevAllowHTTPIssuer 是本机开发开关（对应 DELENS_DEV_ALLOW_HTTP_ISSUER）。
	DevAllowHTTPIssuer string
	// DevInsecureCookie 是开发/内网 HTTP 调试开关（对应 DELENS_DEV_INSECURE_COOKIE）。
	DevInsecureCookie string
}

// MergedSecrets 是合并 YAML 机密与环境变量后的最终机密取值。
// 它由装配层显式传递给各使用方（auth、upstream、adminapi），
// 不再以环境变量形式回注传递——机密的来源与流向在代码中显式可见。
type MergedSecrets struct {
	// AppKey 是 base64 编码的 32 字节应用密钥明文串（未经解析）。
	AppKey string
	// SystemOneAPIKey 与 DecisionsAPIKey 是上游凭证。
	SystemOneAPIKey string
	DecisionsAPIKey string
	// DevAllowHTTPIssuer 是本机开发开关（"true"/"false" 文本）。
	DevAllowHTTPIssuer string
	// DevInsecureCookie 是开发/内网 HTTP 调试开关（"true"/"false" 文本）。
	DevInsecureCookie string
}

// MergeSecrets 合并 YAML 机密与环境变量：环境变量逐项优先，缺失时取 YAML 值。
// 空白（空串或纯空白）的环境变量取值视为未配置——空机密本身无意义，
// 要显式清除某项机密应同时移除 env 与 YAML 取值，而不是把它置空。
// 纯函数，不修改任何输入；这是配置机密的唯一合并点（阶段 3 配置归一）。
func MergeSecrets(sec Secrets, env map[string]string) MergedSecrets {
	pick := func(envKey, yamlVal string) string {
		if v := strings.TrimSpace(env[envKey]); v != "" {
			return v
		}
		return yamlVal
	}
	return MergedSecrets{
		AppKey:             pick("DELENS_APP_KEY", sec.AppKey),
		DevAllowHTTPIssuer: pick("DELENS_DEV_ALLOW_HTTP_ISSUER", sec.DevAllowHTTPIssuer),
		DevInsecureCookie:  pick("DELENS_DEV_INSECURE_COOKIE", sec.DevInsecureCookie),
		SystemOneAPIKey:    pick("DELENS_UPSTREAM_SYSTEMONE_API_KEY", sec.SystemOneAPIKey),
		DecisionsAPIKey:    pick("DELENS_UPSTREAM_DECISIONS_API_KEY", sec.DecisionsAPIKey),
	}
}

// LoadWithSecrets 与 Load 相同，但额外返回配置文件中的机密取值。
func LoadWithSecrets(env map[string]string, args []string) (Config, Secrets, error) {
	if err := rejectOIDC(env); err != nil {
		return Config{}, Secrets{}, err
	}

	cfg := defaults()
	var secrets Secrets

	path, err := configPath(env, args)
	if err != nil {
		return Config{}, Secrets{}, err
	}
	if path != "" {
		fileCfg, err := loadYAMLFile(path)
		if err != nil {
			return Config{}, Secrets{}, err
		}
		if err := applyFile(&cfg, fileCfg); err != nil {
			return Config{}, Secrets{}, err
		}
		secrets = Secrets{
			AppKey:             strings.TrimSpace(fileCfg.AppKey),
			DevAllowHTTPIssuer: strings.TrimSpace(fileCfg.DevAllowHTTPIssuer),
			DevInsecureCookie:  strings.TrimSpace(fileCfg.DevInsecureCookie),
			SystemOneAPIKey:    strings.TrimSpace(fileCfg.Upstream.SystemOneAPIKey),
			DecisionsAPIKey:    strings.TrimSpace(fileCfg.Upstream.DecisionsAPIKey),
		}
	}

	if err := applyEnv(&cfg, env); err != nil {
		return Config{}, Secrets{}, err
	}
	if err := applyFlags(&cfg, args); err != nil {
		return Config{}, Secrets{}, err
	}
	if err := validate(cfg); err != nil {
		return Config{}, Secrets{}, err
	}

	cfg.Warnings = unknownKeyWarnings(env)
	return cfg, secrets, nil
}

// fileConfig 是 YAML 配置文件的结构。键名使用 snake_case，未知键会被拒绝以防笔误。
// 应用密钥（app_key）与上游凭证（upstream.*.api_key）只进入运行环境，不写入 Config 结构，
// 与对应环境变量的处理保持一致。
type fileConfig struct {
	ListenAddr string `yaml:"listen_addr"`
	LogLevel   string `yaml:"log_level"`
	Log        struct {
		Level      string `yaml:"level"`
		File       string `yaml:"file"`
		Rotation   *bool  `yaml:"rotation"`
		MaxSize    *int   `yaml:"max_size"`
		MaxAge     *int   `yaml:"max_age"`
		MaxBackups *int   `yaml:"max_backups"`
		Compress   *bool  `yaml:"compress"`
	} `yaml:"log"`
	MaxRequestBytes int64  `yaml:"max_request_bytes"`
	ShutdownTimeout string `yaml:"shutdown_timeout"`

	// AppKey 是 base64 编码的 32 字节应用密钥（对应 DELENS_APP_KEY）；机密，不进入 Config。
	AppKey string `yaml:"app_key"`
	// DevAllowHTTPIssuer 对应 DELENS_DEV_ALLOW_HTTP_ISSUER（true/false）。
	DevAllowHTTPIssuer string `yaml:"dev_allow_http_issuer"`
	// DevInsecureCookie 对应 DELENS_DEV_INSECURE_COOKIE（true/false）。
	DevInsecureCookie string `yaml:"dev_insecure_cookie"`

	Extract struct {
		MaxDepth int `yaml:"max_depth"`
		MaxBytes int `yaml:"max_bytes"`
	} `yaml:"extract"`

	DefaultDegradePolicy string `yaml:"default_degrade_policy"`
	Fixtures             struct {
		MinLevel string `yaml:"min_level"`
	} `yaml:"fixtures"`

	Database struct {
		URL         string `yaml:"url"`
		MaxConns    int    `yaml:"max_conns"`
		ConnBudget  int    `yaml:"conn_budget"`
		ReconcileIn string `yaml:"rules_reconcile_interval"`
	} `yaml:"database"`

	Upstream struct {
		SystemOneURL    string `yaml:"systemone_url"`
		DecisionsURL    string `yaml:"decisions_url"`
		SystemOneAPIKey string `yaml:"systemone_api_key"`
		DecisionsAPIKey string `yaml:"decisions_api_key"`
		Timeout         string `yaml:"timeout"`
		MaxRespBytes    int64  `yaml:"max_response_bytes"`
	} `yaml:"upstream"`

	// OIDC 仅用于识别并拒绝：OIDC 配置只能写入数据库，不得出现在配置文件中。
	OIDC map[string]any `yaml:"oidc"`
}

// parseDurationLoose 解析 YAML 中的时长字符串，空字符串表示未配置。
func parseDurationLoose(key, v string) (time.Duration, bool, error) {
	if strings.TrimSpace(v) == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return 0, false, fmt.Errorf("配置文件 %s 不是有效时长（例如 15s）：%q", key, v)
	}
	return d, true, nil
}

// configPath 确定配置文件路径：--config/-config 标志优先于 DELENS_CONFIG 环境变量。
// 在正式解析标志之前手工扫描（正式解析会因其他标志而失败），支持
// `--config path`、`--config=path` 与单横线形式；未指定时返回空串。
func configPath(env map[string]string, args []string) (string, error) {
	for i, a := range args {
		if a == "--config" || a == "-config" {
			if i+1 >= len(args) {
				return "", fmt.Errorf("命令行参数错误：%s 需要一个配置文件路径", a)
			}
			return args[i+1], nil
		}
		if v, ok := strings.CutPrefix(a, "--config="); ok {
			return v, nil
		}
		if v, ok := strings.CutPrefix(a, "-config="); ok {
			return v, nil
		}
	}
	return strings.TrimSpace(env["DELENS_CONFIG"]), nil
}

// loadYAMLFile 读取并解析 YAML 配置文件，严格拒绝未知字段。
func loadYAMLFile(path string) (fileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return fileConfig{}, fmt.Errorf("读取配置文件 %s 失败：%w", path, err)
	}
	var fc fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&fc); err != nil {
		return fileConfig{}, fmt.Errorf("解析配置文件 %s 失败：%w", path, err)
	}
	if fc.OIDC != nil {
		// OIDC 配置只能写入数据库（与环境变量的 DELENS_OIDC_* 拒绝规则一致）。
		return fileConfig{}, fmt.Errorf("配置文件 %s 不得包含 oidc 配置：OIDC 配置只能通过初始化界面写入数据库", path)
	}
	return fc, nil
}

// applyFile 把 YAML 配置写入 cfg（仅覆盖文件中出现的非零值）。
func applyFile(cfg *Config, fc fileConfig) error {
	if fc.ListenAddr != "" {
		cfg.ListenAddr = fc.ListenAddr
	}
	if fc.LogLevel != "" {
		cfg.LogLevel = fc.LogLevel
	}
	if fc.Log.Level != "" {
		cfg.LogLevel = fc.Log.Level
	}
	if fc.Log.File != "" {
		cfg.LogFile = strings.TrimSpace(fc.Log.File)
	}
	if fc.Log.Rotation != nil {
		cfg.LogRotation = *fc.Log.Rotation
	}
	if fc.Log.MaxSize != nil {
		cfg.LogMaxSize = *fc.Log.MaxSize
	}
	if fc.Log.MaxAge != nil {
		cfg.LogMaxAge = *fc.Log.MaxAge
	}
	if fc.Log.MaxBackups != nil {
		cfg.LogMaxBackups = *fc.Log.MaxBackups
	}
	if fc.Log.Compress != nil {
		cfg.LogCompress = *fc.Log.Compress
	}
	if fc.MaxRequestBytes != 0 {
		cfg.MaxRequestBytes = fc.MaxRequestBytes
	}
	if d, ok, err := parseDurationLoose("shutdown_timeout", fc.ShutdownTimeout); err != nil {
		return err
	} else if ok {
		cfg.ShutdownTimeout = d
	}
	if fc.Extract.MaxDepth != 0 {
		cfg.ExtractMaxDepth = fc.Extract.MaxDepth
	}
	if fc.Extract.MaxBytes != 0 {
		cfg.ExtractMaxBytes = fc.Extract.MaxBytes
	}
	if fc.DefaultDegradePolicy != "" {
		cfg.DefaultDegradePolicy = strings.TrimSpace(fc.DefaultDegradePolicy)
	}
	if fc.Fixtures.MinLevel != "" {
		cfg.FixturesMinLevel = strings.TrimSpace(fc.Fixtures.MinLevel)
	}
	if fc.Database.URL != "" {
		cfg.DatabaseURL = strings.TrimSpace(fc.Database.URL)
	}
	if fc.Database.MaxConns != 0 {
		cfg.DBMaxConns = fc.Database.MaxConns
	}
	if fc.Database.ConnBudget != 0 {
		cfg.DBConnBudget = fc.Database.ConnBudget
	}
	if d, ok, err := parseDurationLoose("database.rules_reconcile_interval", fc.Database.ReconcileIn); err != nil {
		return err
	} else if ok {
		cfg.RulesReconcileInterval = d
	}
	if fc.Upstream.SystemOneURL != "" {
		cfg.UpstreamSystemOneURL = strings.TrimSpace(fc.Upstream.SystemOneURL)
	}
	if fc.Upstream.DecisionsURL != "" {
		cfg.UpstreamDecisionsURL = strings.TrimSpace(fc.Upstream.DecisionsURL)
	}
	if d, ok, err := parseDurationLoose("upstream.timeout", fc.Upstream.Timeout); err != nil {
		return err
	} else if ok {
		cfg.UpstreamTimeout = d
	}
	if fc.Upstream.MaxRespBytes != 0 {
		cfg.UpstreamMaxResponseBytes = fc.Upstream.MaxRespBytes
	}
	return nil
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
	if v, ok := env["DELENS_LOG_FILE"]; ok {
		cfg.LogFile = strings.TrimSpace(v)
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
	if v, ok := env["DELENS_FIXTURES_MIN_LEVEL"]; ok {
		cfg.FixturesMinLevel = strings.TrimSpace(v)
	}
	if v, ok := env["DELENS_DEFAULT_DEGRADE_POLICY"]; ok {
		cfg.DefaultDegradePolicy = strings.TrimSpace(v)
	}

	return errors.Join(
		parseBool(env, "DELENS_LOG_ROTATION", &cfg.LogRotation),
		parseInt(env, "DELENS_LOG_MAX_SIZE", &cfg.LogMaxSize),
		parseInt(env, "DELENS_LOG_MAX_AGE", &cfg.LogMaxAge),
		parseInt(env, "DELENS_LOG_MAX_BACKUPS", &cfg.LogMaxBackups),
		parseBool(env, "DELENS_LOG_COMPRESS", &cfg.LogCompress),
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

// parseBool 在环境变量存在时把它解析为布尔值写入 dst；不存在时保持 dst 不变。
func parseBool(env map[string]string, key string, dst *bool) error {
	v, ok := env[key]
	if !ok {
		return nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return fmt.Errorf("%s 不是有效布尔值（true/false）：%q", key, v)
	}
	*dst = b
	return nil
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
	logFile := fs.String("log-file", "", "日志文件路径，覆盖 DELENS_LOG_FILE")
	// --config 已在配置加载前置阶段读取，这里仅需登记以免被当作未知标志。
	_ = fs.String("config", "", "YAML 配置文件路径，覆盖 DELENS_CONFIG")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("命令行参数错误：%w", err)
	}
	if *listen != "" {
		cfg.ListenAddr = *listen
	}
	if *logLevel != "" {
		cfg.LogLevel = *logLevel
	}
	if *logFile != "" {
		cfg.LogFile = strings.TrimSpace(*logFile)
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
	if cfg.LogMaxSize <= 0 {
		errs = append(errs, errors.New("DELENS_LOG_MAX_SIZE 必须为正数"))
	}
	if cfg.LogMaxAge < 0 {
		errs = append(errs, errors.New("DELENS_LOG_MAX_AGE 不能为负数"))
	}
	if cfg.LogMaxBackups < 0 {
		errs = append(errs, errors.New("DELENS_LOG_MAX_BACKUPS 不能为负数"))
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
	if _, ok := validFixtureLevels[cfg.FixturesMinLevel]; !ok {
		errs = append(errs, fmt.Errorf("DELENS_FIXTURES_MIN_LEVEL 必须是 doc-derived 或 captured：%q", cfg.FixturesMinLevel))
	}
	if _, ok := validDegradePolicies[cfg.DefaultDegradePolicy]; !ok {
		errs = append(errs, fmt.Errorf("DELENS_DEFAULT_DEGRADE_POLICY 必须是 open 或 close：%q", cfg.DefaultDegradePolicy))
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
