// Package upstream 是决策上游的 HTTP 客户端（按协议独立分池的多端点调度、被动熔断与故障转移）。
//
// 协议约束（ADR-0007）：每个调用协议使用独立账号池，不做跨协议桥接或转换。
// 失败被分类为类型化的 *Error，路由（TASK-17）依据 Error.Kind 与 Error.Fallback 决定降级或原样回传 4xx。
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

func knownProtocol(p domain.Protocol) bool {
	return p == domain.ProtocolSystemOne || p == domain.ProtocolDecisions
}

// EndpointURL 规范化配置的上游地址：路径未以协议路径段（如 /systemone）结尾时
// 自动补齐该段——用户习惯是只填到上游 base（如 …/v1），协议路由由 DeLens 补全；
// 已含协议段的地址幂等不动（等价于配置了完整地址）。
// query/fragment（如有）保留在拼接后的路径之后；%2F 编码斜杠不被解码成路径分隔符。
func EndpointURL(base string, p domain.Protocol) string {
	suffix := "/" + string(p)
	u, err := url.Parse(base)
	if err != nil {
		// 不可解析的输入按字符串处理（校验层会另行拒绝非法地址）。
		trimmed := strings.TrimRight(base, "/")
		if strings.HasSuffix(trimmed, suffix) {
			return trimmed
		}
		return trimmed + suffix
	}
	// 在转义后的路径形式（EscapedPath）上按字符串操作，保留 %2F 等编码语义。
	escaped := strings.TrimRight(u.EscapedPath(), "/")
	if !strings.HasSuffix(escaped, suffix) {
		escaped += suffix
	}
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		u.Path = strings.TrimRight(u.Path, "/") + suffix
		u.RawPath = ""
		return u.String()
	}
	u.Path = decoded
	// 判断解码后的 Path 按 url 包默认规则转义是否正好等于目标转义形式：
	// 相等则无需 RawPath（默认转义无损）；不等（含 %2F 等必须保留的编码）则显式保留。
	defaultEscaped := (&url.URL{Path: decoded}).EscapedPath()
	if defaultEscaped == escaped {
		u.RawPath = ""
	} else {
		u.RawPath = escaped
	}
	return u.String()
}

// Config 是客户端配置。
type Config struct {
	// Endpoints 为向后兼容的单端点映射（仅当 Accounts 为空时使用）。
	Endpoints map[domain.Protocol]Endpoint
	// Accounts 是按协议分池的多端点账号列表。
	Accounts []Account
	// Timeout 是单次请求（含读取响应体）的默认总超时。
	Timeout time.Duration
	// MaxResponseBytes 是响应体上限。
	MaxResponseBytes int64
	// FailureThreshold 是打开被动熔断所需的连续可重试失败次数（<=0 默认 3）。
	FailureThreshold int
	// OpenCooldown 是触发熔断后的默认冷却时长（<=0 默认 30s）。
	OpenCooldown time.Duration
	// MaxFailoverAttempts 是单次请求内跨账号故障转移的最大尝试次数（<=0 默认 4）。
	MaxFailoverAttempts int
	// Clock 抽象时间来源，便于测试注入。
	Clock func() time.Time
}

// Meta 是单次调用的附加信息。
type Meta struct {
	// TraceID 是传递给上游的 X-Request-Id；为空时取上下文中的 trace id，非法值不传递。
	TraceID string
	// Header 是调用方的请求头。仅 Content-Type 与 Accept 会被转发；
	// Authorization 与所有逐跳头均被丢弃。可为 nil。
	Header http.Header
}

// Response 是上游响应。成功时含状态码、白名单头、体字节与可选的实发模型名；
// KindStatus4xx 失败时同样携带完整响应以便原样回传；其他失败只携带状态码与白名单头，不含体。
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	// Model 记录账号级模型改写后实际发送的模型名；未改写时为空（由路由回落为请求原 model）。
	Model string
}

// Client 是支持多端点调度、被动熔断与故障转移的决策上游客户端，并发安全。
type Client struct {
	cfg                 Config
	pools               map[domain.Protocol]*protocolPool
	maxFailoverAttempts int
	clock               func() time.Time
	http                *http.Client
	logger              *zap.Logger
}

// New 校验配置并创建客户端。logger 为 nil 时不输出日志。
// 配置错误不回显地址或凭证取值。
func New(cfg Config, logger *zap.Logger) (*Client, error) {
	var errs []error
	if cfg.Timeout <= 0 {
		errs = append(errs, errors.New("上游请求超时必须为正时长"))
	}
	if cfg.MaxResponseBytes <= 0 {
		errs = append(errs, errors.New("上游响应体上限必须为正数"))
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = defaultFailureThreshold
	}
	if cfg.OpenCooldown <= 0 {
		cfg.OpenCooldown = defaultOpenCooldown
	}
	maxAttempts := cfg.MaxFailoverAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxFailoverAttempts
	}

	var activeAccounts []Account
	if len(cfg.Accounts) > 0 {
		for _, acc := range cfg.Accounts {
			if !knownProtocol(acc.Protocol) {
				errs = append(errs, fmt.Errorf("不支持的上游协议 %q", acc.Protocol))
				continue
			}
			// 已停用或草稿（无地址/无凭证）账号不进入活跃池；跳过其 URL/凭证格式校验以避免阻塞同池其它健康账号热更新。
			acc.URL = strings.TrimSpace(acc.URL)
			if !acc.Enabled || acc.URL == "" || acc.APIKey.IsEmpty() {
				continue
			}
			if err := validateAccountURL(acc.Protocol, acc.URL); err != nil {
				errs = append(errs, err)
				continue
			}
			if HasControlOrSpace(acc.APIKey.Reveal()) {
				errs = append(errs, fmt.Errorf("%s 上游账号凭证含有空白或控制字符", acc.Protocol))
				continue
			}
			activeAccounts = append(activeAccounts, acc)
		}
	} else {
		protocols := make([]string, 0, len(cfg.Endpoints))
		for p := range cfg.Endpoints {
			protocols = append(protocols, string(p))
		}
		sort.Strings(protocols)
		var synthID int64 = -1
		for _, name := range protocols {
			p := domain.Protocol(name)
			ep := cfg.Endpoints[p]
			if !knownProtocol(p) {
				errs = append(errs, fmt.Errorf("不支持的上游协议 %q", name))
				continue
			}
			if err := validateEndpoint(p, ep); err != nil {
				errs = append(errs, err)
				continue
			}
			activeAccounts = append(activeAccounts, Account{
				ID:       synthID,
				Protocol: p,
				Name:     string(p),
				URL:      ep.URL,
				APIKey:   ep.APIKey,
				Priority: 0,
				Weight:   1,
				Enabled:  true,
				Timeout:  ep.Timeout,
			})
			synthID--
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = zap.NewNop()
	}

	byProto := make(map[domain.Protocol][]Account)
	for _, acc := range activeAccounts {
		byProto[acc.Protocol] = append(byProto[acc.Protocol], acc)
	}
	pools := make(map[domain.Protocol]*protocolPool, len(byProto))
	for p, list := range byProto {
		pools[p] = newProtocolPool(list, cfg.Clock, cfg.FailureThreshold, cfg.OpenCooldown)
	}

	return &Client{
		cfg:                 cfg,
		pools:               pools,
		maxFailoverAttempts: maxAttempts,
		clock:               cfg.Clock,
		logger:              logger,
		http: &http.Client{
			// 总超时由每次请求的 context 控制（覆盖读取响应体）。
			// 不跟随重定向：避免把上游凭证带到其他主机。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func validateAccountURL(p domain.Protocol, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s 上游地址非法：必须是带主机的 http:// 或 https:// 地址", p)
	}
	if u.User != nil {
		return fmt.Errorf("%s 上游地址不得内嵌用户名或密码", p)
	}
	return nil
}

func validateEndpoint(p domain.Protocol, ep Endpoint) error {
	if err := validateAccountURL(p, ep.URL); err != nil {
		return err
	}
	if ep.APIKey.IsEmpty() {
		return fmt.Errorf("%s 缺少上游凭证", p)
	}
	if HasControlOrSpace(ep.APIKey.Reveal()) {
		return fmt.Errorf("%s 上游凭证含有空白或控制字符", p)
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

// Do 在 protocol 对应的账号池内执行优先级加权调度、被动熔断保护与故障转移，返回响应或类型化 *Error。
func (c *Client) Do(ctx context.Context, protocol domain.Protocol, body []byte, meta Meta) (Response, error) {
	start := time.Now()
	traceID := resolveTraceID(ctx, meta)

	resp, err := c.doPool(ctx, protocol, body, meta, traceID)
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

// PoolStatus 返回各协议活跃账号的实时熔断器状态快照（按协议与优先级顺序）。
func (c *Client) PoolStatus() []AccountStatus {
	var out []AccountStatus
	for _, p := range []domain.Protocol{domain.ProtocolSystemOne, domain.ProtocolDecisions} {
		if pool := c.pools[p]; pool != nil {
			out = append(out, pool.statuses()...)
		}
	}
	return out
}

func (c *Client) doPool(ctx context.Context, protocol domain.Protocol, body []byte, meta Meta, traceID string) (Response, error) {
	pool := c.pools[protocol]
	if pool == nil || len(pool.nodes) == 0 {
		return Response{}, newError(KindNotConfigured, 0)
	}

	maxAttempts := min(len(pool.nodes), c.maxFailoverAttempts)
	tried := make(map[int64]bool, maxAttempts)
	var (
		lastResp Response
		lastErr  error
	)

	for attempt := 0; attempt < maxAttempts; attempt++ {
		node, isProbe, allOpen := pool.selectNext(tried)
		if node == nil {
			if allOpen {
				return Response{}, newError(KindCircuitOpen, 0)
			}
			break
		}
		tried[node.account.ID] = true

		resp, err := c.doAttempt(pool, node, isProbe, ctx, body, meta, traceID)

		if err == nil {
			return resp, nil
		}
		var ue *Error
		if !errors.As(err, &ue) || !ue.Fallback() {
			// 非重试 4xx 与调用方取消直接返回，不继续故障转移。
			return resp, err
		}
		lastResp, lastErr = resp, err
	}
	return lastResp, lastErr
}

func (c *Client) doAttempt(pool *protocolPool, node *poolNode, isProbe bool, ctx context.Context, body []byte, meta Meta, traceID string) (Response, error) {
	recorded := false
	if isProbe {
		defer func() {
			if !recorded {
				pool.releaseHalfOpenProbe(node)
			}
		}()
	}
	resp, err := c.doAccount(ctx, node.account, body, meta, traceID)
	recorded = true
	pool.onResult(node, isProbe, resp, err)
	return resp, err
}

// ProbeAccount 对单个账号参数发起一次单点连通性探测（不经过账号池调度与被动熔断）。
// 用于管理端连通性测试；允许空凭证直接发往上游以便诊断 401/403。
func ProbeAccount(ctx context.Context, acc Account, body []byte, defaultTimeout time.Duration, maxResponseBytes int64) (Response, error) {
	if !knownProtocol(acc.Protocol) {
		return Response{}, fmt.Errorf("不支持的上游协议 %q", acc.Protocol)
	}
	acc.URL = strings.TrimSpace(acc.URL)
	if err := validateAccountURL(acc.Protocol, acc.URL); err != nil {
		return Response{}, err
	}
	if !acc.APIKey.IsEmpty() && HasControlOrSpace(acc.APIKey.Reveal()) {
		return Response{}, fmt.Errorf("%s 上游账号凭证含有空白或控制字符", acc.Protocol)
	}
	if defaultTimeout <= 0 {
		defaultTimeout = 10 * time.Second
	}
	if maxResponseBytes <= 0 {
		maxResponseBytes = 64 << 10
	}
	c := &Client{
		cfg: Config{
			Timeout:          defaultTimeout,
			MaxResponseBytes: maxResponseBytes,
		},
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	return c.doAccount(ctx, acc, body, Meta{}, "")
}

func (c *Client) doAccount(ctx context.Context, acc Account, body []byte, meta Meta, traceID string) (Response, error) {
	timeout := acc.Timeout
	if timeout <= 0 {
		timeout = c.cfg.Timeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sendBody, rewritten := rewriteModel(body, acc.Model)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, acc.URL, bytes.NewReader(sendBody))
	if err != nil {
		return Response{}, newError(KindNetwork, 0)
	}
	buildHeaders(req.Header, acc.APIKey, meta, traceID)

	httpResp, err := c.http.Do(req)
	if err != nil {
		return Response{}, c.classifyTransport(ctx, reqCtx, 0, err)
	}
	defer httpResp.Body.Close()

	status := httpResp.StatusCode
	out := Response{StatusCode: status, Header: filterResponseHeader(httpResp.Header)}
	if rewritten {
		out.Model = strings.TrimSpace(acc.Model)
	}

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

// Endpoint 是一个协议的上游端点（向后兼容单端点构造入口）。
type Endpoint struct {
	// URL 是完整的请求地址（DeLens 对它发起 POST）。不得内嵌用户名密码。
	URL string
	// APIKey 是上游凭证，以 "Authorization: Bearer <key>" 发送。
	APIKey Secret
	// Timeout 是该端点单次请求（含读取响应体）的总超时；为零时回退到 Config.Timeout。
	Timeout time.Duration
}

// buildHeaders 设置上游请求头：Content-Type 与 Accept 取自调用方（白名单），
// Authorization 在非空时设为上游凭证，空凭证不发 Authorization 以便探测 401。
func buildHeaders(h http.Header, apiKey Secret, meta Meta, traceID string) {
	h.Set("Content-Type", safeHeaderValue(meta.Header.Get("Content-Type"), "application/json"))
	h.Set("Accept", safeHeaderValue(meta.Header.Get("Accept"), "application/json"))
	if !apiKey.IsEmpty() {
		h.Set("Authorization", "Bearer "+apiKey.Reveal())
	}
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
