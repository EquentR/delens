// Package telemetry 实现审计事件及可选载荷向通用 OTLP/HTTP 与 Langfuse 的异步外发。
package telemetry

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/EquentR/delens/internal/audit"
)

const (
	// ModeDisabled 关闭外部采集外发。
	ModeDisabled = "disabled"
	// ModeOTLP 外发至通用 OTLP/HTTP 服务。
	ModeOTLP = "otlp"
	// ModeLangfuse 外发至新版 Langfuse（OTLP/HTTP Traces + 可选 Scores）。
	ModeLangfuse = "langfuse"

	// ScopeHitOnly 仅外发命中/拦截/降级/跳过事件（与 audit.TierLong 一致）。
	ScopeHitOnly = "hit_only"
	// ScopeAll 外发全部已完成请求。
	ScopeAll = "all"

	// SignalTraces 发送 OTLP Traces。
	SignalTraces = "traces"
	// SignalLogs 发送 OTLP Logs。
	SignalLogs = "logs"

	// EncodingProtobuf 以 application/x-protobuf 发送 OTLP。
	EncodingProtobuf = "protobuf"
	// EncodingJSON 以 application/json 发送 OTLP。
	EncodingJSON = "json"

	// DefaultMaxPayloadBytes 单字段请求/响应体默认截断上限（256 KiB）。
	DefaultMaxPayloadBytes = 256 << 10
)

// Config 描述当前生效的外部采集配置（含运行期明文凭证，禁止日志或响应输出）。
type Config struct {
	Mode                 string
	ExportScope          string
	IncludePayloads      bool
	MaxPayloadBytes      int
	OTLPEndpoint         string
	OTLPSignal           string
	OTLPEncoding         string
	OTLPHeaders          map[string]string
	LangfuseBaseURL      string
	LangfusePublicKey    string
	LangfuseSecretKey    string
	LangfuseExportScores bool
}

// Envelope 是仅驻留内存的外部审计外发信封，永不写入本地 audit_events 表。
type Envelope struct {
	Event                audit.Event
	CallStart            time.Time
	CallEnd              time.Time
	UpstreamCalled       bool
	UpstreamStart        time.Time
	UpstreamEnd          time.Time
	CallerRequestBody    []byte
	CallerResponseBody   []byte
	UpstreamRequestBody  []byte
	UpstreamResponseBody []byte
}

// PreparedItem 是经过 TraceID 规范化与载荷截断后的只读待编码项。
type PreparedItem struct {
	Envelope                  Envelope
	TraceIDHex                string
	TraceIDBytes              [16]byte
	RootSpanIDHex             string
	RootSpanIDBytes           [8]byte
	UpstreamSpanIDHex         string
	UpstreamSpanIDBytes       [8]byte
	IncludePayloads           bool
	CallerRequest             string
	CallerRequestTruncated    bool
	CallerResponse            string
	CallerResponseTruncated   bool
	UpstreamRequest           string
	UpstreamRequestTruncated  bool
	UpstreamResponse          string
	UpstreamResponseTruncated bool
}

// PrepareItem 对 Envelope 执行 TraceID/SpanID 规范化与安全载荷截断，释放大字节切片引用。
func PrepareItem(env Envelope, includePayloads bool, maxPayloadBytes int) PreparedItem {
	if maxPayloadBytes <= 0 {
		maxPayloadBytes = DefaultMaxPayloadBytes
	}
	traceHex, traceBytes := NormalizeTraceID(env.Event.TraceID)
	rootHex, rootBytes, _ := newSpanIDWithBytes()
	var upHex string
	var upBytes [8]byte
	if env.UpstreamCalled {
		upHex, upBytes, _ = newSpanIDWithBytes()
	}

	item := PreparedItem{
		Envelope:            env,
		TraceIDHex:          traceHex,
		TraceIDBytes:        traceBytes,
		RootSpanIDHex:       rootHex,
		RootSpanIDBytes:     rootBytes,
		UpstreamSpanIDHex:   upHex,
		UpstreamSpanIDBytes: upBytes,
		IncludePayloads:     includePayloads,
	}
	// 清空 PreparedItem 内部保留的原始字节切片，防止队列长持有超长请求缓冲。
	item.Envelope.CallerRequestBody = nil
	item.Envelope.CallerResponseBody = nil
	item.Envelope.UpstreamRequestBody = nil
	item.Envelope.UpstreamResponseBody = nil

	if includePayloads {
		item.CallerRequest, item.CallerRequestTruncated = TruncateUTF8(env.CallerRequestBody, maxPayloadBytes)
		item.CallerResponse, item.CallerResponseTruncated = TruncateUTF8(env.CallerResponseBody, maxPayloadBytes)
		if env.UpstreamCalled {
			item.UpstreamRequest, item.UpstreamRequestTruncated = TruncateUTF8(env.UpstreamRequestBody, maxPayloadBytes)
			item.UpstreamResponse, item.UpstreamResponseTruncated = TruncateUTF8(env.UpstreamResponseBody, maxPayloadBytes)
		}
	}
	return item
}

// ShouldExport 判断当前外发模式与范围是否要求外发事件 ev。
func ShouldExport(mode, scope string, ev audit.Event) bool {
	if mode != ModeOTLP && mode != ModeLangfuse {
		return false
	}
	if scope == ScopeAll {
		return true
	}
	return audit.DeriveTier(ev) == audit.TierLong
}

// NormalizeTraceID 把任意合法 trace_id 规范化为 32 位小写 hex 与 16 字节数组：
//   - 已是 32 位 hex 时直接转小写使用；
//   - 非 32 位 hex 的非空字符串使用 SHA-256 前 16 字节确定性映射；
//   - 空值生成随机 16 字节。
func NormalizeTraceID(raw string) (string, [16]byte) {
	var b [16]byte
	if len(raw) == 32 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == 16 {
			copy(b[:], decoded)
			return strings.ToLower(raw), b
		}
	}
	if raw != "" {
		sum := sha256.Sum256([]byte(raw))
		copy(b[:], sum[:16])
		return hex.EncodeToString(b[:]), b
	}
	if _, err := rand.Read(b[:]); err != nil {
		// 退化为全零之外的时间戳熵，保证不 panic。
		now := time.Now().UnixNano()
		for i := range b {
			b[i] = byte(now >> ((i % 8) * 8))
		}
	}
	return hex.EncodeToString(b[:]), b
}

// NewSpanID 生成一个随机 8 字节（16 位小写 hex）Span ID。
func NewSpanID() (string, error) {
	hexStr, _, err := newSpanIDWithBytes()
	return hexStr, err
}

func newSpanIDWithBytes() (string, [8]byte, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", b, fmt.Errorf("生成 SpanID 失败：%w", err)
	}
	return hex.EncodeToString(b[:]), b, nil
}

// TruncateUTF8 按 maxBytes 截断字节切片并回退到合法 UTF-8 字符边界；
// 若载荷含非 UTF-8 字节，会以 '?' 替换非法序列以保证 Protobuf/JSON 字符串字段合法。
func TruncateUTF8(raw []byte, maxBytes int) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	truncated := false
	cut := raw
	if maxBytes > 0 && len(raw) > maxBytes {
		cut = raw[:maxBytes]
		// 仅检查尾部最多 3 字节以对齐多字节 UTF-8 字符边界，避免对整个切片做 O(N^2) 扫描。
		for i := 0; i < 3 && len(cut) > 0 && !utf8.RuneStart(cut[len(cut)-1]); i++ {
			cut = cut[:len(cut)-1]
		}
		if len(cut) > 0 && !utf8.FullRune(lastRuneTail(cut)) {
			// 若最后 1 个字节恰好是未完整多字节字符的起始字节，剥除该字节。
			for len(cut) > 0 {
				b := cut[len(cut)-1]
				cut = cut[:len(cut)-1]
				if utf8.RuneStart(b) {
					break
				}
			}
		}
		truncated = true
	}
	if !utf8.Valid(cut) {
		return strings.ToValidUTF8(string(cut), "?"), truncated
	}
	return string(cut), truncated
}

func lastRuneTail(b []byte) []byte {
	start := len(b) - 4
	if start < 0 {
		start = 0
	}
	for i := len(b) - 1; i >= start; i-- {
		if utf8.RuneStart(b[i]) {
			return b[i:]
		}
	}
	return b[start:]
}

// ResolveOTLPEndpoint 按信号类型补全 OTLP/HTTP 端点路径；若已以 /v1/traces 或 /v1/logs 结尾则保持不变。
func ResolveOTLPEndpoint(raw, signal string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(cleanPath, "/v1/traces") || strings.HasSuffix(cleanPath, "/v1/logs") {
		return raw
	}
	suffix := "/v1/traces"
	if signal == SignalLogs {
		suffix = "/v1/logs"
	}
	u.Path = cleanPath + suffix
	return u.String()
}

// ResolveLangfuseTracesURL 返回新版 Langfuse 的 OTLP/HTTP Traces 端点 URL。
func ResolveLangfuseTracesURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/public/otel/v1/traces"
}

// ResolveLangfuseScoresURL 返回 Langfuse 的 Score REST API URL。
func ResolveLangfuseScoresURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/public/scores"
}
