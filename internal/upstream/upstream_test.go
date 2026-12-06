package upstream_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

const (
	sentinelRaw = "SENTINEL-RAW-7f3a"
	sentinelKey = "SENTINEL-UPSTREAM-KEY"
	callerAuth  = "Bearer SENTINEL-CALLER-TOKEN"
)

// newClient 为 System One 协议创建指向 srv 的客户端，并返回日志观察器。
func newClient(t *testing.T, url string, mutate func(*upstream.Config)) (*upstream.Client, *observer.ObservedLogs) {
	t.Helper()
	cfg := upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: url, APIKey: upstream.NewSecret(sentinelKey)},
		},
		Timeout:          2 * time.Second,
		MaxResponseBytes: 1024,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	core, logs := observer.New(zapcore.DebugLevel)
	c, err := upstream.New(cfg, zap.New(core))
	require.NoError(t, err)
	return c, logs
}

func writeJSON(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func requestBody() []byte { return []byte(`{"state":"` + sentinelRaw + `"}`) }

func TestDo_成功返回状态码白名单头与体字节(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Set-Cookie", "session=SENTINEL-COOKIE")
		w.Header().Set("X-Internal-Debug", "leak")
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, `{"ok":true}`, string(resp.Body))
	assert.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.Empty(t, resp.Header.Values("Set-Cookie"))
	assert.Empty(t, resp.Header.Values("X-Internal-Debug"))
	assert.Empty(t, resp.Header.Values("Connection"))
}

func TestDo_请求头与认证(t *testing.T) {
	var (
		mu   sync.Mutex
		got  http.Header
		body []byte
		meth string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = r.Header.Clone()
		meth = r.Method
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		body = buf[:n]
		writeJSON(200, `{}`)(w, r)
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	callerHeader := http.Header{}
	callerHeader.Set("Authorization", callerAuth)
	callerHeader.Set("Proxy-Authorization", "Basic SENTINEL-PROXY")
	callerHeader.Set("Cookie", "SENTINEL-COOKIE")
	callerHeader.Set("Content-Type", "application/json; charset=utf-8")
	callerHeader.Set("Connection", "keep-alive, X-Hop")
	callerHeader.Set("Keep-Alive", "timeout=5")
	callerHeader.Set("Te", "trailers")
	callerHeader.Set("Upgrade", "websocket")
	callerHeader.Set("X-Hop", "hop")
	callerHeader.Set("X-Request-Id", "caller-supplied-should-not-win")

	_, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(),
		upstream.Meta{TraceID: "trace-abc.123", Header: callerHeader})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, http.MethodPost, meth)
	assert.Equal(t, string(requestBody()), string(body))
	assert.Equal(t, "Bearer "+sentinelKey, got.Get("Authorization"), "必须使用上游凭证，而非调用方 Authorization")
	assert.Equal(t, []string{"Bearer " + sentinelKey}, got.Values("Authorization"))
	assert.Equal(t, "application/json; charset=utf-8", got.Get("Content-Type"))
	assert.Equal(t, "trace-abc.123", got.Get(trace.HeaderName))
	for _, h := range []string{"Proxy-Authorization", "Cookie", "Keep-Alive", "Te", "Upgrade", "X-Hop"} {
		assert.Empty(t, got.Values(h), "头 %s 不应被转发", h)
	}
	assert.NotContains(t, strings.Join(got.Values("Connection"), ","), "X-Hop")
}

func TestDo_缺省ContentType与trace来源(t *testing.T) {
	cases := []struct {
		name      string
		ctx       func() context.Context
		meta      upstream.Meta
		wantTrace string
	}{
		{"meta 的 trace 优先", func() context.Context { return trace.WithContext(context.Background(), "ctx-id") }, upstream.Meta{TraceID: "meta-id"}, "meta-id"},
		{"回落到上下文 trace", func() context.Context { return trace.WithContext(context.Background(), "ctx-id") }, upstream.Meta{}, "ctx-id"},
		{"非法 trace 不传递", context.Background, upstream.Meta{TraceID: "bad id\r\nX-Evil: 1"}, ""},
		{"无 trace", context.Background, upstream.Meta{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Clone()
				writeJSON(200, `{}`)(w, r)
			}))
			defer srv.Close()
			c, _ := newClient(t, srv.URL, nil)

			_, err := c.Do(tc.ctx(), domain.ProtocolSystemOne, requestBody(), tc.meta)
			require.NoError(t, err)
			assert.Equal(t, "application/json", got.Get("Content-Type"))
			assert.Equal(t, tc.wantTrace, got.Get(trace.HeaderName))
			assert.Empty(t, got.Get("X-Evil"))
		})
	}
}

func TestDo_错误分类矩阵(t *testing.T) {
	big := strings.Repeat("a", 4096)
	cases := []struct {
		name         string
		handler      http.HandlerFunc
		wantKind     upstream.Kind
		wantStatus   int
		wantFallback bool
	}{
		{"500", writeJSON(500, `{"error":"`+sentinelRaw+`"}`), upstream.KindStatus5xx, 500, true},
		{"502", writeJSON(502, `{}`), upstream.KindStatus5xx, 502, true},
		{"503", writeJSON(503, `{}`), upstream.KindStatus5xx, 503, true},
		{"429", writeJSON(429, `{"error":"`+sentinelRaw+`"}`), upstream.KindStatus429, 429, true},
		{"401", writeJSON(401, `{"error":"`+sentinelRaw+`"}`), upstream.KindAuth, 401, true},
		{"403", writeJSON(403, `{}`), upstream.KindAuth, 403, true},
		{"400", writeJSON(400, `{"error":"bad"}`), upstream.KindStatus4xx, 400, false},
		{"404", writeJSON(404, `{}`), upstream.KindStatus4xx, 404, false},
		{"422", writeJSON(422, `{}`), upstream.KindStatus4xx, 422, false},
		{"2xx 非 JSON 文本", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html>" + sentinelRaw + "</html>"))
		}, upstream.KindNotJSON, 200, true},
		{"2xx 空体", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }, upstream.KindNotJSON, 200, true},
		{"2xx 截断的 JSON", writeJSON(200, `{"a":`), upstream.KindNotJSON, 200, true},
		{"超大响应（声明长度）", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"a":"` + big + `"}`))
		}, upstream.KindOversize, 200, true},
		{"超大响应（分块）", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			f := w.(http.Flusher)
			_, _ = w.Write([]byte(`{"a":"`))
			f.Flush()
			for i := 0; i < 8; i++ {
				_, _ = w.Write([]byte(big[:1024]))
				f.Flush()
			}
			_, _ = w.Write([]byte(`"}`))
		}, upstream.KindOversize, 200, true},
		{"4xx 也受响应上限约束", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(big))
		}, upstream.KindOversize, 400, true},
		{"3xx 重定向不跟随", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusFound)
		}, upstream.KindUnexpectedStatus, 302, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			c, _ := newClient(t, srv.URL, nil)

			_, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
			require.Error(t, err)
			var ue *upstream.Error
			require.True(t, errors.As(err, &ue))
			assert.Equal(t, tc.wantKind, ue.Kind)
			assert.Equal(t, tc.wantStatus, ue.StatusCode)
			assert.Equal(t, tc.wantFallback, ue.Fallback())
			assertSanitized(t, err.Error(), srv.URL)
		})
	}
}

func TestDo_4xx响应原样回传(t *testing.T) {
	const upstreamBody = `{"error":{"code":"invalid_request","msg":"原生错误"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "x=y")
		w.WriteHeader(422)
		_, _ = w.Write([]byte(upstreamBody))
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	var ue *upstream.Error
	require.True(t, errors.As(err, &ue))
	require.Equal(t, upstream.KindStatus4xx, ue.Kind)
	assert.Equal(t, 422, resp.StatusCode)
	assert.Equal(t, upstreamBody, string(resp.Body))
	assert.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	assert.Empty(t, resp.Header.Values("Set-Cookie"))
	assert.NotContains(t, err.Error(), "原生错误", "错误字符串不含上游响应体")
}

func TestDo_可降级失败的响应不携带上游体(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		writeJSON(429, `{"error":"`+sentinelRaw+`"}`)(w, nil)
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.Error(t, err)
	assert.Equal(t, 429, resp.StatusCode)
	assert.Equal(t, "7", resp.Header.Get("Retry-After"))
	assert.Empty(t, resp.Body)
}

func TestDo_超时与慢响应(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		handler func(release <-chan struct{}) http.HandlerFunc
		ctx     func() (context.Context, context.CancelFunc)
	}{
		{"响应头迟迟不来", 80 * time.Millisecond, func(release <-chan struct{}) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
		}, nil},
		{"响应头已到但体被拖慢", 120 * time.Millisecond, func(release <-chan struct{}) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"a":`))
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
		}, nil},
		{"调用方上下文截止时间更早", 5 * time.Second, func(release <-chan struct{}) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
		}, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 80*time.Millisecond)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(tc.handler(release))
			defer srv.Close()
			defer close(release)
			c, _ := newClient(t, srv.URL, func(cfg *upstream.Config) { cfg.Timeout = tc.timeout })

			ctx, cancel := context.Background(), context.CancelFunc(func() {})
			if tc.ctx != nil {
				ctx, cancel = tc.ctx()
			}
			defer cancel()

			start := time.Now()
			_, err := c.Do(ctx, domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
			require.Error(t, err)
			var ue *upstream.Error
			require.True(t, errors.As(err, &ue))
			assert.Equal(t, upstream.KindTimeout, ue.Kind)
			assert.True(t, ue.Fallback())
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 2*time.Second)
			assertSanitized(t, err.Error(), srv.URL)
		})
	}
}

func TestDo_慢但未超时的响应成功(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		writeJSON(200, `{"slow":true}`)(w, r)
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, `{"slow":true}`, string(resp.Body))
}

func TestDo_调用方取消不可降级(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // 读完请求体后，服务端才会监测客户端断开
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	c, _ := newClient(t, srv.URL, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	_, err := c.Do(ctx, domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	var ue *upstream.Error
	require.True(t, errors.As(err, &ue))
	assert.Equal(t, upstream.KindCanceled, ue.Kind)
	assert.False(t, ue.Fallback())
	assert.ErrorIs(t, err, context.Canceled)
}

func TestDo_连接被拒绝是Network(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // 端口已关闭，连接将被拒绝
	c, logs := newClient(t, url, nil)

	_, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	var ue *upstream.Error
	require.True(t, errors.As(err, &ue))
	assert.Equal(t, upstream.KindNetwork, ue.Kind)
	assert.True(t, ue.Fallback())
	assertSanitized(t, err.Error(), url)
	assertLogsClean(t, logs, url)
}

func TestDo_不重试(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		writeJSON(503, `{}`)(w, r)
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	_, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.Error(t, err)
	assert.EqualValues(t, 1, hits.Load())
}

func TestDo_重定向不跟随且不泄漏凭证(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
		writeJSON(200, `{}`)(w, r)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	_, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.Error(t, err)
	assert.False(t, leaked.Load())
}

func TestDo_协议未配置(t *testing.T) {
	srv := httptest.NewServer(writeJSON(200, `{}`))
	defer srv.Close()
	c, _ := newClient(t, srv.URL, nil)

	for _, p := range []domain.Protocol{domain.ProtocolDecisions, domain.Protocol("nope")} {
		_, err := c.Do(context.Background(), p, requestBody(), upstream.Meta{})
		var ue *upstream.Error
		require.True(t, errors.As(err, &ue), string(p))
		assert.Equal(t, upstream.KindNotConfigured, ue.Kind)
		assert.True(t, ue.Fallback())
	}
}

func TestDo_按协议路由到各自端点(t *testing.T) {
	var s1, dec atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s1.Add(1)
		assert.Equal(t, "Bearer key-one", r.Header.Get("Authorization"))
		writeJSON(200, `{"p":"s1"}`)(w, r)
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dec.Add(1)
		assert.Equal(t, "Bearer key-two", r.Header.Get("Authorization"))
		writeJSON(200, `{"p":"dec"}`)(w, r)
	}))
	defer srv2.Close()
	c, _ := newClient(t, srv1.URL, func(cfg *upstream.Config) {
		cfg.Endpoints = map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: srv1.URL, APIKey: upstream.NewSecret("key-one")},
			domain.ProtocolDecisions: {URL: srv2.URL, APIKey: upstream.NewSecret("key-two")},
		}
	})

	r1, err := c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	require.NoError(t, err)
	r2, err := c.Do(context.Background(), domain.ProtocolDecisions, requestBody(), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, `{"p":"s1"}`, string(r1.Body))
	assert.Equal(t, `{"p":"dec"}`, string(r2.Body))
	assert.EqualValues(t, 1, s1.Load())
	assert.EqualValues(t, 1, dec.Load())
}

// 日志与错误消息不得包含请求体、上游响应体或凭证。
func TestDo_日志不含请求体响应体与凭证(t *testing.T) {
	leakyHandlers := map[string]http.HandlerFunc{
		"成功":     writeJSON(200, `{"echo":"`+sentinelRaw+`"}`),
		"5xx":    writeJSON(500, `{"error":"`+sentinelRaw+`"}`),
		"429":    writeJSON(429, `{"error":"`+sentinelRaw+`"}`),
		"4xx":    writeJSON(400, `{"error":"`+sentinelRaw+`"}`),
		"401":    writeJSON(401, `{"error":"`+sentinelRaw+`","key":"`+sentinelKey+`"}`),
		"非 JSON": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(sentinelRaw)) },
		"超大": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(sentinelRaw + strings.Repeat("x", 4096)))
		},
	}
	for name, h := range leakyHandlers {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			c, logs := newClient(t, srv.URL, nil)

			_, err := c.Do(trace.WithContext(context.Background(), "t-1"), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
			if err != nil {
				assert.NotContains(t, err.Error(), sentinelRaw)
				assert.NotContains(t, err.Error(), sentinelKey)
				assert.NotContains(t, fmt.Sprintf("%+v %#v", err, err), sentinelRaw)
			}
			assertLogsClean(t, logs, srv.URL)
		})
	}
}

func TestDo_失败时记录结构化日志(t *testing.T) {
	cases := []struct {
		name      string
		handler   http.HandlerFunc
		wantLevel zapcore.Level
		wantKind  string
	}{
		{"5xx", writeJSON(502, `{}`), zapcore.WarnLevel, "status_5xx"},
		{"凭证被拒绝需告警", writeJSON(401, `{}`), zapcore.ErrorLevel, "auth"},
		{"4xx 是调用方错误", writeJSON(400, `{}`), zapcore.InfoLevel, "status_4xx"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			c, logs := newClient(t, srv.URL, nil)

			_, _ = c.Do(trace.WithContext(context.Background(), "trace-9"), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, tc.wantLevel, entries[0].Level)
			fields := entries[0].ContextMap()
			assert.Equal(t, tc.wantKind, fields["kind"])
			assert.Equal(t, "trace-9", fields["trace_id"])
			assert.Equal(t, "systemone", fields["protocol"])
		})
	}
}

func TestSecret_不泄漏(t *testing.T) {
	s := upstream.NewSecret(sentinelKey)
	type holder struct {
		K upstream.Secret
		E upstream.Endpoint
	}
	h := holder{K: s, E: upstream.Endpoint{URL: "http://h", APIKey: s}}
	cfg := upstream.Config{Endpoints: map[domain.Protocol]upstream.Endpoint{"x": h.E}}

	js, err := json.Marshal(h)
	require.NoError(t, err)
	for _, out := range []string{
		fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s %q", s, s, s, s, s),
		fmt.Sprintf("%+v %#v", h, h), fmt.Sprintf("%+v %#v", cfg, cfg), string(js),
		fmt.Sprint(zap.Any("k", s)), fmt.Sprint(zap.Reflect("k", h)),
	} {
		assert.NotContains(t, out, sentinelKey)
	}
	assert.Contains(t, s.String(), "REDACTED")
	assert.False(t, s.IsEmpty())
	assert.True(t, upstream.NewSecret("  ").IsEmpty())
}

func TestNew_配置校验(t *testing.T) {
	good := func() upstream.Config {
		return upstream.Config{
			Endpoints: map[domain.Protocol]upstream.Endpoint{
				domain.ProtocolSystemOne: {URL: "https://up.example.com/v1/x", APIKey: upstream.NewSecret(sentinelKey)},
			},
			Timeout:          time.Second,
			MaxResponseBytes: 1024,
		}
	}
	cases := []struct {
		name   string
		mutate func(*upstream.Config)
		want   string // 为空表示应成功
	}{
		{"合法", func(*upstream.Config) {}, ""},
		{"空端点表合法（全部未配置）", func(c *upstream.Config) { c.Endpoints = nil }, ""},
		{"缺少凭证", func(c *upstream.Config) {
			c.Endpoints[domain.ProtocolSystemOne] = upstream.Endpoint{URL: "https://up.example.com/x"}
		}, "缺少上游凭证"},
		{"地址非法", func(c *upstream.Config) {
			c.Endpoints[domain.ProtocolDecisions] = upstream.Endpoint{URL: "ftp://x", APIKey: upstream.NewSecret("k")}
		}, "地址非法"},
		{"地址内嵌凭证", func(c *upstream.Config) {
			c.Endpoints[domain.ProtocolSystemOne] = upstream.Endpoint{URL: "https://u:SENTINEL-PW@h/x", APIKey: upstream.NewSecret("k")}
		}, "内嵌"},
		{"超时非正", func(c *upstream.Config) { c.Timeout = 0 }, "超时"},
		{"响应上限非正", func(c *upstream.Config) { c.MaxResponseBytes = 0 }, "响应体上限"},
		{"不认识的协议", func(c *upstream.Config) {
			c.Endpoints[domain.Protocol("zzz")] = upstream.Endpoint{URL: "https://h/x", APIKey: upstream.NewSecret("k")}
		}, "zzz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := good()
			tc.mutate(&cfg)
			_, err := upstream.New(cfg, nil)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), sentinelKey)
			assert.NotContains(t, err.Error(), "SENTINEL-PW")
		})
	}
}

// TestEndpointURL规范化 验证最终语义（经实测校准）：配置按 base 理解，
// 路径未以协议段结尾时自动补齐 /<protocol>（用户习惯是只填到 /v1）；
// 已含协议段的地址幂等不动；query/fragment 保留在拼接后的路径之后；
// %2F 编码斜杠不被解码成路径分隔符。
func TestEndpointURL规范化(t *testing.T) {
	cases := []struct {
		name string
		base string
		p    domain.Protocol
		want string
	}{
		{"填到v1自动补齐", "https://aihubmix.com/v1", domain.ProtocolSystemOne, "https://aihubmix.com/v1/systemone"},
		{"decisions自动补齐", "https://aihubmix.com/v1", domain.ProtocolDecisions, "https://aihubmix.com/v1/decisions"},
		{"已含协议段幂等", "https://api.example.com/v1/systemone", domain.ProtocolSystemOne, "https://api.example.com/v1/systemone"},
		{"已含协议段带尾斜杠幂等", "https://api.example.com/v1/systemone/", domain.ProtocolSystemOne, "https://api.example.com/v1/systemone"},
		{"尾斜杠不双拼", "https://api.example.com/v1/", domain.ProtocolSystemOne, "https://api.example.com/v1/systemone"},
		{"裸主机补齐", "https://api.example.com", domain.ProtocolDecisions, "https://api.example.com/decisions"},
		{"query保留在拼接后", "https://api.example.com/v1?x=1", domain.ProtocolSystemOne, "https://api.example.com/v1/systemone?x=1"},
		{"编码斜杠保留", "https://host/a%2Fb", domain.ProtocolSystemOne, "https://host/a%2Fb/systemone"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, upstream.EndpointURL(tc.base, tc.p))
		})
	}
}

// TestDo端点超时覆盖全局超时 验证 B4：Endpoint.Timeout 非零时覆盖全局 Config.Timeout。
func TestDo端点超时覆盖全局超时(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// 全局超时 5s，端点超时 50ms：请求应在 50ms 左右超时。
	c, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("k"), Timeout: 50 * time.Millisecond},
		},
		Timeout:          5 * time.Second,
		MaxResponseBytes: 1024,
	}, nil)
	require.NoError(t, err)

	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindTimeout, ue.Kind, "端点超时 50ms 应先生效，而不是全局 5s")
}

// TestDo端点超时为零时回退全局超时 验证 B4：Endpoint.Timeout 为零时使用 Config.Timeout。
func TestDo端点超时为零时回退全局超时(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("k")},
		},
		Timeout:          50 * time.Millisecond,
		MaxResponseBytes: 1024,
	}, nil)
	require.NoError(t, err)

	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, requestBody(), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindTimeout, ue.Kind, "端点未设超时，全局 50ms 应生效")
}

func TestError_Fallback矩阵(t *testing.T) {
	cases := map[upstream.Kind]bool{
		upstream.KindTimeout:          true,
		upstream.KindNetwork:          true,
		upstream.KindStatus5xx:        true,
		upstream.KindStatus429:        true,
		upstream.KindAuth:             true,
		upstream.KindOversize:         true,
		upstream.KindNotJSON:          true,
		upstream.KindUnexpectedStatus: true,
		upstream.KindNotConfigured:    true,
		upstream.KindCircuitOpen:      true,
		upstream.KindStatus4xx:        false,
		upstream.KindCanceled:         false,
	}
	for k, want := range cases {
		assert.Equal(t, want, (&upstream.Error{Kind: k}).Fallback(), string(k))
	}
}

func TestProbeAccount_支持无凭证探测与模型改写及错误体保留(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(string(body), `"model":"bad-model"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"model not found: bad-model"}}`))
			return
		}
		assert.Contains(t, string(body), `"model":"good-model"`)
		writeJSON(200, `{"ok":true}`)(w, r)
	}))
	defer srv.Close()

	// 无凭证应发往上游并按 401 返回 KindAuth，而非本地配置错误。
	_, err := upstream.ProbeAccount(context.Background(), upstream.Account{
		Protocol: domain.ProtocolSystemOne,
		URL:      srv.URL,
	}, requestBody(), 2*time.Second, 64<<10)
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindAuth, ue.Kind)

	// 模型改写 + 400 错误体保留。
	resp, err := upstream.ProbeAccount(context.Background(), upstream.Account{
		Protocol: domain.ProtocolSystemOne,
		URL:      srv.URL,
		APIKey:   upstream.NewSecret("k"),
		Model:    "bad-model",
	}, requestBody(), 2*time.Second, 64<<10)
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindStatus4xx, ue.Kind)
	assert.Contains(t, string(resp.Body), "model not found: bad-model")

	// 正常改写后可达。
	resp, err = upstream.ProbeAccount(context.Background(), upstream.Account{
		Protocol: domain.ProtocolSystemOne,
		URL:      srv.URL,
		APIKey:   upstream.NewSecret("k"),
		Model:    "good-model",
	}, requestBody(), 2*time.Second, 64<<10)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "good-model", resp.Model)
}

// assertSanitized 断言错误字符串不含上游地址、请求体哨兵与凭证。
func assertSanitized(t *testing.T, msg, url string) {
	t.Helper()
	assert.NotContains(t, msg, sentinelRaw)
	assert.NotContains(t, msg, sentinelKey)
	assert.NotContains(t, msg, url)
	assert.NotContains(t, msg, strings.TrimPrefix(url, "http://"))
}

// assertLogsClean 断言所有日志条目（消息与字段）不含哨兵、凭证与上游地址。
func assertLogsClean(t *testing.T, logs *observer.ObservedLogs, url string) {
	t.Helper()
	for _, e := range logs.All() {
		blob := e.Message + fmt.Sprint(e.ContextMap())
		assert.NotContains(t, blob, sentinelRaw)
		assert.NotContains(t, blob, sentinelKey)
		assert.NotContains(t, blob, "SENTINEL-CALLER-TOKEN")
		assert.NotContains(t, blob, strings.TrimPrefix(url, "http://"))
	}
}
