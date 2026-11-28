package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	defaultHTTPTimeout      = 10 * time.Second
	defaultMaxResponseBytes = 1 << 20
	maxRedirects            = 3
)

// ValidationError 表示提交内容或提供方的 discovery 文档不合格。消息可直接展示给提交者，
// 不含 client secret。
type ValidationError struct {
	Msg string
}

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, a ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, a...)}
}

// errResponseTooLarge 表示对端响应体超过上限。
var errResponseTooLarge = errors.New("响应体超过大小上限")

// checkURL 校验 URL 可作为对外访问或回调地址：必须是绝对 URL、无用户信息与片段、
// 使用 HTTPS；开发开关打开时放宽到回环地址的 HTTP。
func (s *InitService) checkURL(field, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return invalid("%s 不是有效的绝对 URL", field)
	}
	if u.User != nil || u.Fragment != "" {
		return invalid("%s 不得包含用户信息或片段", field)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if s.opts.AllowInsecureLoopback && isLoopbackHost(u.Hostname()) {
			return nil
		}
	}
	return invalid("%s 必须使用 HTTPS", field)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// httpClient 构造对外 HTTP 客户端：总超时、响应体上限、重定向次数与 HTTPS 约束。
func (s *InitService) httpClient() *http.Client {
	timeout := s.opts.HTTPTimeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	maxBytes := s.opts.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	base := s.opts.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &limitTransport{base: base, max: maxBytes},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("重定向次数过多")
			}
			return s.checkURL("重定向目标", req.URL.String())
		},
	}
}

// limitTransport 限制响应体大小：超限时读取返回 errResponseTooLarge。
type limitTransport struct {
	base http.RoundTripper
	max  int64
}

func (t *limitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > t.max {
		_ = resp.Body.Close()
		return nil, errResponseTooLarge
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.max}
	return resp, nil
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, errResponseTooLarge
	}
	// 多读 1 字节以区分"恰好等于上限"与"超过上限"。
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return n, errResponseTooLarge
	}
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }

// clientContext 把受限 HTTP 客户端注入 ctx，供 go-oidc 与 oauth2 共用。
func (s *InitService) clientContext(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, s.httpClient())
}

// discover 获取并校验 discovery 文档：issuer 与配置完全一致，必须含授权、令牌端点与 JWKS，
// 且这些端点同样满足 HTTPS 约束。返回的 Provider 已绑定受限 HTTP 客户端。
func (s *InitService) discover(ctx context.Context, issuer string) (*oidc.Provider, error) {
	ctx = s.clientContext(ctx)
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		var mismatch *oidc.IssuerMismatchError
		if errors.As(err, &mismatch) {
			return nil, invalid("discovery 文档的 issuer（%s）与配置的 issuer（%s）不一致", mismatch.Discovered, mismatch.Provided)
		}
		return nil, invalid("discovery 获取失败：%s", briefErr(err))
	}

	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := provider.Claims(&meta); err != nil {
		return nil, invalid("discovery 文档无法解析")
	}
	endpoints := []struct{ name, value string }{
		{"authorization_endpoint", provider.Endpoint().AuthURL},
		{"token_endpoint", provider.Endpoint().TokenURL},
		{"jwks_uri", meta.JWKSURI},
	}
	for _, ep := range endpoints {
		if ep.value == "" {
			return nil, invalid("discovery 文档缺少必要字段 %s", ep.name)
		}
		if err := s.checkURL("discovery 文档中的 "+ep.name, ep.value); err != nil {
			return nil, err
		}
	}
	return provider, nil
}

// briefErr 把底层错误压缩为适合返回给提交者的单行短消息。
func briefErr(err error) string {
	msg := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	return msg
}
