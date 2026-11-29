// Package upstream 是决策上游的 HTTP 客户端（阶段一：每个调用协议一个端点）。
//
// 阶段一约束（ADR-0007 第 5 条、OD-07）：上游协议与调用协议一致，不做运行时协议桥接；
// 不重试、不做健康检查或熔断（阶段二）。失败被分类为类型化的 *Error，
// 路由（TASK-17）依据 Error.Kind 与 Error.Fallback 决定降级或原样回传 4xx。
//
// 本包只依赖通用叶子包 domain 与 trace，不依赖 config、adapter：配置由装配层映射为 Config。
// 请求体、响应体与凭证不会出现在日志与错误字符串中。
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// 各协议的配置环境变量名。上游地址由 config 加载，凭证由本包直接从环境读取。
const (
	systemOneURLEnv    = "DELENS_UPSTREAM_SYSTEMONE_URL"
	decisionsURLEnv    = "DELENS_UPSTREAM_DECISIONS_URL"
	systemOneAPIKeyEnv = "DELENS_UPSTREAM_SYSTEMONE_API_KEY"
	decisionsAPIKeyEnv = "DELENS_UPSTREAM_DECISIONS_API_KEY"
)

// EndpointURL 把配置的上游 base 地址规范化为完整请求地址：统一在路径尾部追加协议路径段
// （如 /systemone）。已以该路径段结尾时幂等返回，不重复拼接。
// query/fragment（如有）保留在拼接后的路径之后，不会被吞进路径段。
// 配置侧（数据库、环境变量、YAML）只保存 base 地址，拼接在使用点统一进行（B3 语义）。
// 地址无法解析时退化为字符串拼接——上游校验会在更早的环节拒绝非法地址。
func EndpointURL(base string, p domain.Protocol) string {
	suffix := "/" + string(p)
	u, err := url.Parse(base)
	if err != nil {
		// 不可解析的输入按字符串处理（校验层会另行拒绝）。
		trimmed := strings.TrimRight(base, "/")
		if strings.HasSuffix(trimmed, suffix) {
			return trimmed
		}
		return trimmed + suffix
	}
	// 在转义后的路径形式（EscapedPath）上按字符串操作，避免编码斜杠（%2F）被解码成
	// 真实路径分隔符而改变语义。协议名是小写字母（suffix 本身无需转义）。
	// RawPath 承载转义形式：同时设置解码后的 Path 使 url 包认可 RawPath 为合法转义。
	escaped := strings.TrimRight(u.EscapedPath(), "/")
	if !strings.HasSuffix(escaped, suffix) {
		escaped += suffix
	}
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		// 输入含有非法转义序列：退化为解码路径拼接（校验层会另行拒绝非法地址）。
		u.Path = strings.TrimRight(u.Path, "/") + suffix
		u.RawPath = ""
		return u.String()
	}
	u.Path = decoded
	if esc2 := u.EscapedPath(); esc2 == escaped {
		// 默认转义与原转义一致（无需设置 RawPath）。
		u.RawPath = ""
	} else {
		// 默认转义会丢失 %2F 等编码：显式保留原始转义形式。
		u.RawPath = escaped
	}
	return u.String()
}

// CredentialEnv 返回承载该协议上游凭证的环境变量名；协议未知时返回空字符串。
func CredentialEnv(p domain.Protocol) string {
	switch p {
	case domain.ProtocolSystemOne:
		return systemOneAPIKeyEnv
	case domain.ProtocolDecisions:
		return decisionsAPIKeyEnv
	default:
		return ""
	}
}

func urlEnv(p domain.Protocol) string {
	switch p {
	case domain.ProtocolSystemOne:
		return systemOneURLEnv
	case domain.ProtocolDecisions:
		return decisionsURLEnv
	default:
		return ""
	}
}

// Endpoint 是一个协议的上游端点。
type Endpoint struct {
	// URL 是完整的请求地址（DeLens 对它发起 POST）。不得内嵌用户名密码。
	URL string
	// APIKey 是上游凭证，以 "Authorization: Bearer <key>" 发送。
	APIKey Secret
	// Timeout 是该端点单次请求（含读取响应体）的总超时；为零时回退到 Config.Timeout。
	Timeout time.Duration
}

// Config 是客户端配置。
type Config struct {
	// Endpoints 按调用协议给出上游端点；上游协议与调用协议一致。
	Endpoints map[domain.Protocol]Endpoint
	// Timeout 是单次请求（含读取响应体）的总超时。
	Timeout time.Duration
	// MaxResponseBytes 是响应体上限。
	MaxResponseBytes int64
}

// Meta 是单次调用的附加信息。
type Meta struct {
	// TraceID 是传递给上游的 X-Request-Id；为空时取上下文中的 trace id，非法值不传递。
	TraceID string
	// Header 是调用方的请求头。仅 Content-Type 与 Accept 会被转发；
	// Authorization 与所有逐跳头均被丢弃。可为 nil。
	Header http.Header
}

// Response 是上游响应。成功时含状态码、白名单头与体字节；
// KindStatus4xx 失败时同样携带完整响应以便原样回传；其他失败只携带状态码与白名单头，不含体。
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// Client 是决策上游客户端，可被并发使用。
type Client struct {
	cfg    Config
	http   *http.Client
	logger *zap.Logger
}

// New 校验配置并创建客户端。logger 为 nil 时不输出日志。
// 配置错误只指出环境变量名，不回显地址或凭证取值。
func New(cfg Config, logger *zap.Logger) (*Client, error) {
	var errs []error
	if cfg.Timeout <= 0 {
		errs = append(errs, errors.New("上游请求超时必须为正时长"))
	}
	if cfg.MaxResponseBytes <= 0 {
		errs = append(errs, errors.New("上游响应体上限必须为正数"))
	}

	protocols := make([]string, 0, len(cfg.Endpoints))
	for p := range cfg.Endpoints {
		protocols = append(protocols, string(p))
	}
	sort.Strings(protocols)
	for _, name := range protocols {
		p := domain.Protocol(name)
		ep := cfg.Endpoints[p]
		if urlEnv(p) == "" {
			errs = append(errs, fmt.Errorf("不支持的上游协议 %q", name))
			continue
		}
		if err := validateEndpoint(p, ep); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	if logger == nil {
		logger = zap.NewNop()
	}
	eps := make(map[domain.Protocol]Endpoint, len(cfg.Endpoints))
	for p, ep := range cfg.Endpoints {
		eps[p] = ep
	}
	cfg.Endpoints = eps

	return &Client{
		cfg:    cfg,
		logger: logger,
		http: &http.Client{
			// 总超时由每次请求的 context 控制（覆盖读取响应体）。
			// 不跟随重定向：避免把上游凭证带到其他主机。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func validateEndpoint(p domain.Protocol, ep Endpoint) error {
	u, err := url.Parse(ep.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s 必须是带主机的 http:// 或 https:// 地址", urlEnv(p))
	}
	if u.User != nil {
		return fmt.Errorf("%s 不得内嵌用户名或密码：上游凭证只能通过环境变量提供", urlEnv(p))
	}
	if ep.APIKey.IsEmpty() {
		return fmt.Errorf("缺少上游凭证 %s", CredentialEnv(p))
	}
	if HasControlOrSpace(ep.APIKey.Reveal()) {
		return fmt.Errorf("%s 含有空白或控制字符", CredentialEnv(p))
	}
	return nil
}

// HasControlOrSpace 报告字符串是否含有空白或控制字符（含空格、制表符、换行与 DEL）。
// 凭证类取值不得含这类字符；管理 API 与上游客户端共用此校验（B6 去重）。
func HasControlOrSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// Do 把 body 以 POST 转发给 protocol 对应的上游端点。
//
// 失败时返回 *Error（可用 errors.As 取得）。其中 KindStatus4xx 同时返回完整 Response，
// 调用方应原样回传；Fallback() 为 true 的分类应触发降级。
// 不重试。
func (c *Client) Do(ctx context.Context, protocol domain.Protocol, body []byte, meta Meta) (Response, error) {
	start := time.Now()
	traceID := resolveTraceID(ctx, meta)

	resp, err := c.do(ctx, protocol, body, meta, traceID)
	if err != nil {
		c.logFailure(protocol, traceID, err, time.Since(start))
		return resp, err
	}
	c.logger.Debug("上游请求成功",
		zap.String("protocol", string(protocol)),
		zap.String("trace_id", traceID),
		zap.Int("status", resp.StatusCode),
		zap.Int("response_bytes", len(resp.Body)),
		zap.Duration("duration", time.Since(start)))
	return resp, nil
}

func (c *Client) do(ctx context.Context, protocol domain.Protocol, body []byte, meta Meta, traceID string) (Response, error) {
	ep, ok := c.cfg.Endpoints[protocol]
	if !ok {
		return Response{}, newError(KindNotConfigured, 0)
	}

	// 端点超时优先于全局超时；端点未配置（零值）时回退到全局值。
	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = c.cfg.Timeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, ep.URL, bytes.NewReader(body))
	if err != nil {
		// 地址已在 New 中校验；到这里属于不可预期的构造失败，按网络错误处理且不回显原因。
		return Response{}, newError(KindNetwork, 0)
	}
	buildHeaders(req.Header, ep, meta, traceID)

	httpResp, err := c.http.Do(req)
	if err != nil {
		return Response{}, c.classifyTransport(ctx, reqCtx, 0, err)
	}
	defer httpResp.Body.Close()

	status := httpResp.StatusCode
	out := Response{StatusCode: status, Header: filterResponseHeader(httpResp.Header)}

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return out, newError(KindAuth, status)
	case status == http.StatusTooManyRequests:
		return out, newError(KindStatus429, status)
	case status >= 500 && status <= 599:
		return out, newError(KindStatus5xx, status)
	case status < 200 || (status >= 300 && status < 400):
		return out, newError(KindUnexpectedStatus, status)
	}

	// 2xx 与其余 4xx：需要读取响应体。
	if httpResp.ContentLength > c.cfg.MaxResponseBytes {
		return out, newError(KindOversize, status)
	}
	data, err := io.ReadAll(io.LimitReader(httpResp.Body, c.cfg.MaxResponseBytes+1))
	if err != nil {
		return out, c.classifyTransport(ctx, reqCtx, status, err)
	}
	if int64(len(data)) > c.cfg.MaxResponseBytes {
		return out, newError(KindOversize, status)
	}

	if status >= 400 {
		out.Body = data
		return out, newError(KindStatus4xx, status)
	}
	if !json.Valid(data) {
		return out, newError(KindNotJSON, status)
	}
	out.Body = data
	return out, nil
}

// classifyTransport 把传输或读取错误分类；原始错误（可能含地址）被丢弃。
func (c *Client) classifyTransport(parent, req context.Context, status int, err error) *Error {
	switch {
	case errors.Is(parent.Err(), context.Canceled):
		return newError(KindCanceled, status)
	case errors.Is(parent.Err(), context.DeadlineExceeded), errors.Is(req.Err(), context.DeadlineExceeded):
		return newError(KindTimeout, status)
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return newError(KindTimeout, status)
	}
	if errors.Is(err, context.Canceled) {
		return newError(KindCanceled, status)
	}
	return newError(KindNetwork, status)
}

func (c *Client) logFailure(protocol domain.Protocol, traceID string, err error, d time.Duration) {
	var ue *Error
	if !errors.As(err, &ue) {
		return
	}
	// 只记录分类、状态码与耗时；绝不记录请求体、响应体、地址或凭证。
	fields := []zap.Field{
		zap.String("protocol", string(protocol)),
		zap.String("trace_id", traceID),
		zap.String("kind", string(ue.Kind)),
		zap.Int("status", ue.StatusCode),
		zap.Bool("fallback", ue.Fallback()),
		zap.Duration("duration", d),
	}
	switch ue.Kind {
	case KindAuth:
		c.logger.Error("上游拒绝了 DeLens 的凭证（401/403），请检查上游凭证配置；本次按可降级处理", fields...)
	case KindStatus4xx:
		c.logger.Info("上游返回调用方错误，响应将原样回传", fields...)
	case KindCanceled:
		c.logger.Debug("上游请求被调用方取消", fields...)
	default:
		c.logger.Warn("上游请求失败", fields...)
	}
}

func resolveTraceID(ctx context.Context, meta Meta) string {
	for _, id := range []string{meta.TraceID, trace.FromContext(ctx)} {
		if id != "" {
			if trace.Valid(id) {
				return id
			}
			return "" // 显式给出但非法的 id 不回落，也不传递
		}
	}
	return ""
}

// buildHeaders 设置上游请求头：Content-Type 与 Accept 取自调用方（白名单），Authorization 恒为上游凭证。
func buildHeaders(h http.Header, ep Endpoint, meta Meta, traceID string) {
	h.Set("Content-Type", safeHeaderValue(meta.Header.Get("Content-Type"), "application/json"))
	h.Set("Accept", safeHeaderValue(meta.Header.Get("Accept"), "application/json"))
	h.Set("Authorization", "Bearer "+ep.APIKey.Reveal())
	if traceID != "" {
		h.Set(trace.HeaderName, traceID)
	}
}

func safeHeaderValue(v, def string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return def
	}
	for i := 0; i < len(v); i++ {
		if (v[i] < ' ' && v[i] != '\t') || v[i] == 0x7f {
			return def
		}
	}
	return v
}

// 允许回传给调用方的上游响应头（白名单）；Set-Cookie、逐跳头等一律丢弃。
func filterResponseHeader(src http.Header) http.Header {
	out := http.Header{}
	for _, name := range []string{"Content-Type", "Retry-After"} {
		if v := src.Values(name); len(v) > 0 {
			out[name] = append([]string(nil), v...)
		}
	}
	for name, v := range src {
		if strings.HasPrefix(name, "X-Ratelimit-") {
			out[name] = append([]string(nil), v...)
		}
	}
	return out
}
