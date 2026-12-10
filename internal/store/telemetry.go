package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
	"gorm.io/gorm"
)

const (
	// TelemetryModeDisabled 关闭外部采集外发。
	TelemetryModeDisabled = "disabled"
	// TelemetryModeOTLP 外发到通用 OTLP/HTTP 服务。
	TelemetryModeOTLP = "otlp"
	// TelemetryModeLangfuse 外发到新版 Langfuse（OTLP/HTTP Traces + 可选 Scores）。
	TelemetryModeLangfuse = "langfuse"

	// TelemetryScopeHitOnly 仅外发命中/拦截/降级/跳过事件（与 TierLong 一致）。
	TelemetryScopeHitOnly = "hit_only"
	// TelemetryScopeAll 外发全部网关请求。
	TelemetryScopeAll = "all"

	// OTLPSignalTraces 发送 OTLP Traces（/v1/traces）。
	OTLPSignalTraces = "traces"
	// OTLPSignalLogs 发送 OTLP Logs（/v1/logs）。
	OTLPSignalLogs = "logs"

	// OTLPEncodingProtobuf 以 application/x-protobuf 编码。
	OTLPEncodingProtobuf = "protobuf"
	// OTLPEncodingJSON 以 application/json 编码。
	OTLPEncodingJSON = "json"

	// DefaultTelemetryMaxPayloadBytes 默认单字段载荷截断上限（256 KiB）。
	DefaultTelemetryMaxPayloadBytes = 256 << 10
	// MinTelemetryMaxPayloadBytes 允许的最小载荷截断上限（1 KiB）。
	MinTelemetryMaxPayloadBytes = 1024
	// MaxTelemetryMaxPayloadBytes 允许的最大载荷截断上限（1 MiB）。
	MaxTelemetryMaxPayloadBytes = 1 << 20
)

// ErrInvalidTelemetryConfig 表示外部采集配置校验未通过。
var ErrInvalidTelemetryConfig = errors.New("外部采集配置无效")

// ErrMissingAppKey 表示未配置 DELENS_APP_KEY，无法加解密外部采集凭证。
var ErrMissingAppKey = errors.New("缺少应用密钥，无法加解密外部采集凭证")

// telemetryAAD 为外部采集凭证分配独立加密 AAD，绝不复用其他模块前缀。
func telemetryAAD(keyVersion int) string {
	return "delens/telemetry/v" + strconv.Itoa(keyVersion)
}

// TelemetrySettings 是外部采集配置的只读脱敏视图（不含明文密钥或 Header 值）。
type TelemetrySettings struct {
	Mode                 string    `json:"mode"`
	ExportScope          string    `json:"export_scope"`
	IncludePayloads      bool      `json:"include_payloads"`
	MaxPayloadBytes      int       `json:"max_payload_bytes"`
	OTLPEndpoint         string    `json:"otlp_endpoint"`
	OTLPSignal           string    `json:"otlp_signal"`
	OTLPEncoding         string    `json:"otlp_encoding"`
	OTLPHeaderNames      []string  `json:"otlp_header_names"`
	LangfuseBaseURL      string    `json:"langfuse_base_url"`
	LangfusePublicKey    string    `json:"langfuse_public_key"`
	HasLangfuseSecret    bool      `json:"has_langfuse_secret"`
	LangfuseExportScores bool      `json:"langfuse_export_scores"`
	Version              int64     `json:"version"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// EffectiveTelemetrySettings 是运行期生效配置（含解密后的明文凭证，禁止日志或 API 输出）。
type EffectiveTelemetrySettings struct {
	TelemetrySettings
	OTLPHeaders       map[string]string
	LangfuseSecretKey string
}

// TelemetryInput 是更新外部采集配置的输入参数。
//
// 凭证局部更新语义：
//   - OTLPHeaders == nil：完整保留既有 Headers；非 nil 时按传入集合整体替换，其中某键值为 nil 表示沿用该键旧值。
//   - LangfuseSecretKey == nil：保留既有密钥；指向空串 "" 表示清空；非空字符串加密替换。
type TelemetryInput struct {
	Mode                 string
	ExportScope          string
	IncludePayloads      bool
	MaxPayloadBytes      int
	OTLPEndpoint         string
	OTLPSignal           string
	OTLPEncoding         string
	OTLPHeaders          map[string]*string
	LangfuseBaseURL      string
	LangfusePublicKey    string
	LangfuseSecretKey    *string
	LangfuseExportScores bool
}

// TelemetryStore 管理 telemetry_settings 单行表，并发安全。
type TelemetryStore struct {
	s          *Store
	cipher     Cipher
	keyVersion int
}

// NewTelemetryStore 返回外部采集配置仓储。cipher 可为 nil（仅读取脱敏视图或保存无凭证配置）。
func NewTelemetryStore(s *Store, cipher Cipher) *TelemetryStore {
	return &TelemetryStore{s: s, cipher: cipher, keyVersion: 1}
}

type telemetryRow struct {
	Mode                     string    `gorm:"column:mode"`
	ExportScope              string    `gorm:"column:export_scope"`
	IncludePayloads          bool      `gorm:"column:include_payloads"`
	MaxPayloadBytes          int       `gorm:"column:max_payload_bytes"`
	OTLPEndpoint             string    `gorm:"column:otlp_endpoint"`
	OTLPSignal               string    `gorm:"column:otlp_signal"`
	OTLPEncoding             string    `gorm:"column:otlp_encoding"`
	OTLPHeadersCiphertext    []byte    `gorm:"column:otlp_headers_ciphertext"`
	OTLPHeaderNames          string    `gorm:"column:otlp_header_names"`
	LangfuseBaseURL          string    `gorm:"column:langfuse_base_url"`
	LangfusePublicKey        string    `gorm:"column:langfuse_public_key"`
	LangfuseSecretCiphertext []byte    `gorm:"column:langfuse_secret_ciphertext"`
	LangfuseExportScores     bool      `gorm:"column:langfuse_export_scores"`
	KeyVersion               int       `gorm:"column:key_version"`
	Version                  int64     `gorm:"column:version"`
	UpdatedAt                time.Time `gorm:"column:updated_at"`
}

func defaultTelemetryView() TelemetrySettings {
	return TelemetrySettings{
		Mode:            TelemetryModeDisabled,
		ExportScope:     TelemetryScopeHitOnly,
		IncludePayloads: true,
		MaxPayloadBytes: DefaultTelemetryMaxPayloadBytes,
		OTLPSignal:      OTLPSignalTraces,
		OTLPEncoding:    OTLPEncodingProtobuf,
		OTLPHeaderNames: []string{},
	}
}

func (r telemetryRow) view() TelemetrySettings {
	names := pgArrayToSlice(r.OTLPHeaderNames)
	if names == nil {
		names = []string{}
	}
	return TelemetrySettings{
		Mode:                 r.Mode,
		ExportScope:          r.ExportScope,
		IncludePayloads:      r.IncludePayloads,
		MaxPayloadBytes:      r.MaxPayloadBytes,
		OTLPEndpoint:         r.OTLPEndpoint,
		OTLPSignal:           r.OTLPSignal,
		OTLPEncoding:         r.OTLPEncoding,
		OTLPHeaderNames:      names,
		LangfuseBaseURL:      r.LangfuseBaseURL,
		LangfusePublicKey:    r.LangfusePublicKey,
		HasLangfuseSecret:    len(r.LangfuseSecretCiphertext) > 0,
		LangfuseExportScores: r.LangfuseExportScores,
		Version:              r.Version,
		UpdatedAt:            r.UpdatedAt,
	}
}

func normalizeTelemetryInput(in TelemetryInput) TelemetryInput {
	in.Mode = strings.TrimSpace(in.Mode)
	in.ExportScope = strings.TrimSpace(in.ExportScope)
	in.OTLPEndpoint = strings.TrimSpace(in.OTLPEndpoint)
	in.OTLPSignal = strings.TrimSpace(in.OTLPSignal)
	in.OTLPEncoding = strings.TrimSpace(in.OTLPEncoding)
	in.LangfuseBaseURL = strings.TrimSpace(in.LangfuseBaseURL)
	in.LangfusePublicKey = strings.TrimSpace(in.LangfusePublicKey)

	if in.ExportScope == "" {
		in.ExportScope = TelemetryScopeHitOnly
	}
	if in.MaxPayloadBytes == 0 {
		in.MaxPayloadBytes = DefaultTelemetryMaxPayloadBytes
	}
	if in.OTLPSignal == "" {
		in.OTLPSignal = OTLPSignalTraces
	}
	if in.OTLPEncoding == "" {
		in.OTLPEncoding = OTLPEncodingProtobuf
	}
	return in
}

// ValidateTelemetryInput 校验外部采集输入参数。hasExistingHeaders 与 hasExistingSecret 用于判断局部留空时旧凭证是否存在。
func ValidateTelemetryInput(in TelemetryInput, hasExistingHeaders, hasExistingSecret bool) error {
	in = normalizeTelemetryInput(in)

	switch in.Mode {
	case TelemetryModeDisabled, TelemetryModeOTLP, TelemetryModeLangfuse:
	default:
		return fmt.Errorf("%w：mode 必须是 disabled、otlp 或 langfuse", ErrInvalidTelemetryConfig)
	}
	switch in.ExportScope {
	case TelemetryScopeHitOnly, TelemetryScopeAll:
	default:
		return fmt.Errorf("%w：export_scope 必须是 hit_only 或 all", ErrInvalidTelemetryConfig)
	}
	if in.MaxPayloadBytes < MinTelemetryMaxPayloadBytes || in.MaxPayloadBytes > MaxTelemetryMaxPayloadBytes {
		return fmt.Errorf("%w：max_payload_bytes 必须在 %d 到 %d 之间",
			ErrInvalidTelemetryConfig, MinTelemetryMaxPayloadBytes, MaxTelemetryMaxPayloadBytes)
	}
	switch in.OTLPSignal {
	case OTLPSignalTraces, OTLPSignalLogs:
	default:
		return fmt.Errorf("%w：otlp_signal 必须是 traces 或 logs", ErrInvalidTelemetryConfig)
	}
	switch in.OTLPEncoding {
	case OTLPEncodingProtobuf, OTLPEncodingJSON:
	default:
		return fmt.Errorf("%w：otlp_encoding 必须是 protobuf 或 json", ErrInvalidTelemetryConfig)
	}

	if err := validateTelemetryHeaders(in.OTLPHeaders); err != nil {
		return err
	}

	switch in.Mode {
	case TelemetryModeOTLP:
		if err := validateHTTPURL(in.OTLPEndpoint, "otlp_endpoint"); err != nil {
			return err
		}
		if in.OTLPHeaders == nil && !hasExistingHeaders {
			// 允许无鉴权的内网 OTLP Collector。
		}
	case TelemetryModeLangfuse:
		if err := validateHTTPURL(in.LangfuseBaseURL, "langfuse_base_url"); err != nil {
			return err
		}
		if in.LangfusePublicKey == "" {
			return fmt.Errorf("%w：langfuse 模式必须提供 langfuse_public_key", ErrInvalidTelemetryConfig)
		}
		hasSecret := hasExistingSecret
		if in.LangfuseSecretKey != nil {
			hasSecret = strings.TrimSpace(*in.LangfuseSecretKey) != ""
		}
		if !hasSecret {
			return fmt.Errorf("%w：langfuse 模式必须提供 langfuse_secret_key", ErrInvalidTelemetryConfig)
		}
	}
	return nil
}

func validateHTTPURL(raw, field string) error {
	if raw == "" {
		return fmt.Errorf("%w：%s 不能为空", ErrInvalidTelemetryConfig, field)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("%w：%s 必须是合法且不含用户凭证的 http 或 https URL", ErrInvalidTelemetryConfig, field)
	}
	return nil
}

func validateTelemetryHeaders(headers map[string]*string) error {
	if headers == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(headers))
	for rawName, val := range headers {
		name := strings.TrimSpace(rawName)
		if name == "" || !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("%w：otlp_headers 包含非法 Header 名称 %q", ErrInvalidTelemetryConfig, rawName)
		}
		lower := strings.ToLower(name)
		switch lower {
		case "content-type", "content-encoding", "content-length", "host":
			return fmt.Errorf("%w：otlp_headers 不允许覆盖保留 HTTP 头 %q", ErrInvalidTelemetryConfig, name)
		}
		if _, dup := seen[lower]; dup {
			return fmt.Errorf("%w：otlp_headers 存在大小写重复的 Header 名称 %q", ErrInvalidTelemetryConfig, name)
		}
		seen[lower] = struct{}{}
		if val != nil {
			if strings.ContainsAny(*val, "\r\n") || !httpguts.ValidHeaderFieldValue(*val) {
				return fmt.Errorf("%w：otlp_headers[%q] 包含非法 Header 值", ErrInvalidTelemetryConfig, name)
			}
		}
	}
	return nil
}

func loadTelemetryRow(tx *gorm.DB) (telemetryRow, bool, error) {
	var rows []telemetryRow
	err := tx.Raw(`
		SELECT mode, export_scope, include_payloads, max_payload_bytes,
		       otlp_endpoint, otlp_signal, otlp_encoding, otlp_headers_ciphertext, otlp_header_names,
		       langfuse_base_url, langfuse_public_key, langfuse_secret_ciphertext, langfuse_export_scores,
		       key_version, version, updated_at
		FROM telemetry_settings
		WHERE id = 1`).Scan(&rows).Error
	if err != nil {
		return telemetryRow{}, false, fmt.Errorf("读取外部采集配置失败：%w", err)
	}
	if len(rows) == 0 {
		return telemetryRow{}, false, nil
	}
	return rows[0], true, nil
}

// Get 读取外部采集配置脱敏视图。
func (ts *TelemetryStore) Get(ctx context.Context) (TelemetrySettings, error) {
	row, ok, err := loadTelemetryRow(ts.s.DB.WithContext(ctx))
	if err != nil {
		return TelemetrySettings{}, err
	}
	if !ok {
		return defaultTelemetryView(), nil
	}
	return row.view(), nil
}

// GetEffective 读取并解密运行期生效的外部采集配置（含明文凭证，禁止日志输出）。
func (ts *TelemetryStore) GetEffective(ctx context.Context) (EffectiveTelemetrySettings, error) {
	row, ok, err := loadTelemetryRow(ts.s.DB.WithContext(ctx))
	if err != nil {
		return EffectiveTelemetrySettings{}, err
	}
	if !ok {
		return EffectiveTelemetrySettings{
			TelemetrySettings: defaultTelemetryView(),
			OTLPHeaders:       map[string]string{},
		}, nil
	}
	eff := EffectiveTelemetrySettings{
		TelemetrySettings: row.view(),
		OTLPHeaders:       map[string]string{},
	}
	aad := telemetryAAD(row.KeyVersion)
	if len(row.OTLPHeadersCiphertext) > 0 {
		if ts.cipher == nil {
			return EffectiveTelemetrySettings{}, fmt.Errorf("%w：无法解密外部采集 Header", ErrMissingAppKey)
		}
		plain, err := ts.cipher.Decrypt(aad, row.OTLPHeadersCiphertext)
		if err != nil {
			return EffectiveTelemetrySettings{}, err
		}
		if err := json.Unmarshal(plain, &eff.OTLPHeaders); err != nil {
			return EffectiveTelemetrySettings{}, fmt.Errorf("解析外部采集 Header 密文失败：%w", err)
		}
	}
	if len(row.LangfuseSecretCiphertext) > 0 {
		if ts.cipher == nil {
			return EffectiveTelemetrySettings{}, fmt.Errorf("%w：无法解密 Langfuse 密钥", ErrMissingAppKey)
		}
		plain, err := ts.cipher.Decrypt(aad, row.LangfuseSecretCiphertext)
		if err != nil {
			return EffectiveTelemetrySettings{}, err
		}
		eff.LangfuseSecretKey = string(plain)
	}
	return eff, nil
}

// Save 校验、加密凭证并原子更新外部采集配置，同事务递增配置版本并发送热更新通知。
func (ts *TelemetryStore) Save(ctx context.Context, in TelemetryInput) (TelemetrySettings, error) {
	in = normalizeTelemetryInput(in)

	var out TelemetrySettings
	err := ts.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		existing, exists, err := loadTelemetryRow(tx)
		if err != nil {
			return err
		}
		hasExistingHeaders := exists && len(existing.OTLPHeadersCiphertext) > 0
		hasExistingSecret := exists && len(existing.LangfuseSecretCiphertext) > 0
		if err := ValidateTelemetryInput(in, hasExistingHeaders, hasExistingSecret); err != nil {
			return err
		}

		headersCipher := existing.OTLPHeadersCiphertext
		headerNames := pgArrayToSlice(existing.OTLPHeaderNames)
		if in.OTLPHeaders != nil {
			headersCipher, headerNames, err = ts.resolveHeaders(existing, in.OTLPHeaders)
			if err != nil {
				return err
			}
		} else if exists && len(headersCipher) > 0 && existing.KeyVersion != ts.keyVersion {
			if ts.cipher == nil {
				return fmt.Errorf("%w：无法迁移保留的 Header 密钥版本", ErrMissingAppKey)
			}
			plain, err := ts.cipher.Decrypt(telemetryAAD(existing.KeyVersion), headersCipher)
			if err != nil {
				return err
			}
			headersCipher, err = ts.cipher.Encrypt(telemetryAAD(ts.keyVersion), plain)
			if err != nil {
				return fmt.Errorf("重加密外部采集 Header 失败：%w", err)
			}
		}

		secretCipher := existing.LangfuseSecretCiphertext
		if in.LangfuseSecretKey != nil {
			trimmed := strings.TrimSpace(*in.LangfuseSecretKey)
			if trimmed == "" {
				secretCipher = nil
			} else {
				if ts.cipher == nil {
					return fmt.Errorf("%w：无法加密保存 Langfuse 密钥", ErrMissingAppKey)
				}
				secretCipher, err = ts.cipher.Encrypt(telemetryAAD(ts.keyVersion), []byte(trimmed))
				if err != nil {
					return fmt.Errorf("加密 Langfuse 密钥失败：%w", err)
				}
			}
		} else if exists && len(secretCipher) > 0 && existing.KeyVersion != ts.keyVersion {
			if ts.cipher == nil {
				return fmt.Errorf("%w：无法迁移保留的 Langfuse 密钥版本", ErrMissingAppKey)
			}
			plain, err := ts.cipher.Decrypt(telemetryAAD(existing.KeyVersion), secretCipher)
			if err != nil {
				return err
			}
			secretCipher, err = ts.cipher.Encrypt(telemetryAAD(ts.keyVersion), plain)
			if err != nil {
				return fmt.Errorf("重加密 Langfuse 密钥失败：%w", err)
			}
		}

		saveKeyVer := ts.keyVersion
		if len(headersCipher) == 0 && len(secretCipher) == 0 {
			saveKeyVer = ts.keyVersion
		} else if ts.cipher == nil && exists && existing.KeyVersion > 0 {
			saveKeyVer = existing.KeyVersion
		}

		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}

		res := tx.Exec(`
			INSERT INTO telemetry_settings (
				id, mode, export_scope, include_payloads, max_payload_bytes,
				otlp_endpoint, otlp_signal, otlp_encoding, otlp_headers_ciphertext, otlp_header_names,
				langfuse_base_url, langfuse_public_key, langfuse_secret_ciphertext, langfuse_export_scores,
				key_version, version, updated_at
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?::text[], ?, ?, ?, ?, ?, ?, now())
			ON CONFLICT (id) DO UPDATE SET
				mode = EXCLUDED.mode,
				export_scope = EXCLUDED.export_scope,
				include_payloads = EXCLUDED.include_payloads,
				max_payload_bytes = EXCLUDED.max_payload_bytes,
				otlp_endpoint = EXCLUDED.otlp_endpoint,
				otlp_signal = EXCLUDED.otlp_signal,
				otlp_encoding = EXCLUDED.otlp_encoding,
				otlp_headers_ciphertext = EXCLUDED.otlp_headers_ciphertext,
				otlp_header_names = EXCLUDED.otlp_header_names,
				langfuse_base_url = EXCLUDED.langfuse_base_url,
				langfuse_public_key = EXCLUDED.langfuse_public_key,
				langfuse_secret_ciphertext = EXCLUDED.langfuse_secret_ciphertext,
				langfuse_export_scores = EXCLUDED.langfuse_export_scores,
				key_version = EXCLUDED.key_version,
				version = EXCLUDED.version,
				updated_at = now()`,
			in.Mode, in.ExportScope, in.IncludePayloads, in.MaxPayloadBytes,
			in.OTLPEndpoint, in.OTLPSignal, in.OTLPEncoding, headersCipher, EncodePGTextArray(headerNames),
			in.LangfuseBaseURL, in.LangfusePublicKey, secretCipher, in.LangfuseExportScores,
			saveKeyVer, version)
		if res.Error != nil {
			return fmt.Errorf("保存外部采集配置失败：%w", res.Error)
		}
		if err := notifyChange(tx, telemetryChangeScope, version); err != nil {
			return fmt.Errorf("发出外部采集配置变更通知失败：%w", err)
		}

		saved, _, err := loadTelemetryRow(tx)
		if err != nil {
			return err
		}
		out = saved.view()
		return nil
	})
	if err != nil {
		return TelemetrySettings{}, err
	}
	return out, nil
}

func (ts *TelemetryStore) resolveHeaders(existing telemetryRow, incoming map[string]*string) ([]byte, []string, error) {
	if len(incoming) == 0 {
		return nil, []string{}, nil
	}

	var oldHeaders map[string]string
	needExisting := false
	for _, v := range incoming {
		if v == nil {
			needExisting = true
			break
		}
	}
	if needExisting {
		if len(existing.OTLPHeadersCiphertext) == 0 {
			return nil, nil, fmt.Errorf("%w：存在保留旧值的 Header，但尚未存储任何旧 Header", ErrInvalidTelemetryConfig)
		}
		if ts.cipher == nil {
			return nil, nil, fmt.Errorf("%w：无法读取既有外部采集 Header", ErrMissingAppKey)
		}
		plain, err := ts.cipher.Decrypt(telemetryAAD(existing.KeyVersion), existing.OTLPHeadersCiphertext)
		if err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(plain, &oldHeaders); err != nil {
			return nil, nil, fmt.Errorf("解析既有外部采集 Header 密文失败：%w", err)
		}
	}

	merged := make(map[string]string, len(incoming))
	names := make([]string, 0, len(incoming))
	for rawName, val := range incoming {
		name := strings.TrimSpace(rawName)
		if val == nil {
			prev, ok := FindHeaderCaseInsensitive(oldHeaders, name)
			if !ok {
				return nil, nil, fmt.Errorf("%w：otlp_headers[%q] 指定保留旧值但该键不存在", ErrInvalidTelemetryConfig, name)
			}
			merged[name] = prev
		} else {
			merged[name] = *val
		}
		names = append(names, name)
	}
	sort.Strings(names)

	if ts.cipher == nil {
		return nil, nil, fmt.Errorf("%w：无法加密保存外部采集 Header", ErrMissingAppKey)
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, fmt.Errorf("序列化外部采集 Header 失败：%w", err)
	}
	cipherBytes, err := ts.cipher.Encrypt(telemetryAAD(ts.keyVersion), encoded)
	if err != nil {
		return nil, nil, fmt.Errorf("加密外部采集 Header 失败：%w", err)
	}
	return cipherBytes, names, nil
}

// FindHeaderCaseInsensitive 按大小写不敏感方式从 Header map 中查找指定键名。
func FindHeaderCaseInsensitive(m map[string]string, name string) (string, bool) {
	if v, ok := m[name]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}
