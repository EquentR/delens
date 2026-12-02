package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/trace"
)

const sentinel = "SENTINEL-RAW-7f3a"

func newTestServer(t *testing.T, checks ...server.ReadyCheck) (http.Handler, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)
	h := server.New(cfg, server.Deps{Logger: zap.New(core), ReadinessChecks: checks})
	return h, logs
}

func do(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthz返回200JSON(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ok", body["status"])
}

func TestReadyz无检查项时就绪(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestReadyz检查项失败返回503并列出名称(t *testing.T) {
	h, _ := newTestServer(t,
		server.ReadyCheck{Name: "database", Check: func(context.Context) error { return nil }},
		server.ReadyCheck{Name: "snapshot", Check: func(context.Context) error { return errors.New("尚无有效快照") }},
	)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var body struct {
		Status string   `json:"status"`
		Failed []string `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "not_ready", body.Status)
	assert.Equal(t, []string{"snapshot"}, body.Failed)
}

func TestTraceID未提供时生成并回写(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	id := rec.Header().Get("X-Request-Id")
	assert.True(t, trace.Valid(id), "id=%q", id)
}

func TestTraceID合法值被沿用(t *testing.T) {
	h, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Request-Id", "caller-trace-001")
	rec := do(h, req)
	assert.Equal(t, "caller-trace-001", rec.Header().Get("X-Request-Id"))
}

func TestTraceID非法值被重新生成(t *testing.T) {
	h, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Request-Id", "bad id;with junk")
	rec := do(h, req)
	got := rec.Header().Get("X-Request-Id")
	assert.NotEqual(t, "bad id;with junk", got)
	assert.True(t, trace.Valid(got))
}

func TestAccessLog含字段且不含请求体与查询参数(t *testing.T) {
	h, logs := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/healthz?token="+sentinel, strings.NewReader(`{"text":"`+sentinel+`"}`))
	req.Header.Set("X-Request-Id", "log-trace-1")
	rec := do(h, req)

	entries := logs.FilterMessage("请求完成").All()
	require.Len(t, entries, 1)
	fields := entries[0].ContextMap()
	assert.Equal(t, "log-trace-1", fields["trace_id"])
	assert.Equal(t, "POST", fields["method"])
	assert.Equal(t, "/healthz", fields["path"])
	assert.EqualValues(t, rec.Code, fields["status"])
	assert.Contains(t, fields, "duration_ms")

	for _, e := range logs.All() {
		assert.NotContains(t, e.Message, sentinel)
		for k, v := range e.ContextMap() {
			assert.NotContains(t, k, sentinel)
			assert.NotContains(t, toString(v), sentinel)
		}
	}
}

func TestV1与API未命中返回JSON404(t *testing.T) {
	h, _ := newTestServer(t)
	for _, path := range []string{"/v1/unknown", "/api/unknown"} {
		rec := do(h, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/json", path)
	}
}

func TestServe_取消上下文后优雅退出并完成在途请求(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ctx, ln, h, 5*time.Second) }()

	respCh := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			respCh <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		respCh <- string(b)
	}()

	<-started
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)

	assert.Equal(t, "done", <-respCh)
	select {
	case err := <-serveErr:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Serve 未在期限内退出")
	}
}

func TestServe_退出超时返回错误(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-block
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ctx, ln, h, 100*time.Millisecond) }()
	go func() { _, _ = http.Get("http://" + ln.Addr().String() + "/") }()
	<-started
	cancel()
	select {
	case err := <-serveErr:
		assert.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Serve 未在超时后返回")
	}
}

func toString(v any) string {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(v)
	return buf.String()
}

func TestMaxRequestBytes_限制管理入口且放行决策入口给Gateway处理(t *testing.T) {
	var gwCalled atomic.Bool
	cfg, err := config.Load(map[string]string{"DELENS_MAX_REQUEST_BYTES": "32"}, nil)
	require.NoError(t, err)

	h := server.New(cfg, server.Deps{
		Gateway: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gwCalled.Store(true)
			w.WriteHeader(http.StatusOK)
		}),
	})

	// /api/* 超出 MaxRequestBytes（已知 ContentLength）时返回 413。
	apiReq := httptest.NewRequest(http.MethodPost, "/api/rules/1", strings.NewReader(strings.Repeat("a", 40)))
	apiRec := do(h, apiReq)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiRec.Code)
	assert.Contains(t, apiRec.Body.String(), "body_too_large")

	// /v1/* 不被 server 层拦截，交由 Gateway 按协议限制与格式处理。
	v1Req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(strings.Repeat("a", 40)))
	v1Rec := do(h, v1Req)
	assert.Equal(t, http.StatusOK, v1Rec.Code)
	assert.True(t, gwCalled.Load())
}
