// 哨兵测试（G4）：在请求与上游响应中植入 SENTINEL 字符串，
// 断言它不出现在审计事件序列化结果与 zap 日志中。
// 集成测试（build tag: integration）中额外断言审计表所有列。
package gateway_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

const sentinel = "SENTINEL-RAW-7f3a"

// sentinelUpstreamResponse 构造包含哨兵字符串的假上游响应。
// 注意：响应体中虽含哨兵，但审计事件不应包含任何原文。
func sentinelSOResponse() string {
	return `{"model":"` + sentinel + `-model","answers":{"q1":{"type":"noul","noul":0.1}},"usage":{"input_tokens":10,"output_tokens":5}}`
}

func sentinelDECResponse() string {
	return `{"model":"` + sentinel + `-model","answers":[{"type":"predicate","name":"q1","probability":0.1}],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`
}

// TestGateway_哨兵_请求与响应原文不进入审计事件 验证 G4 要求：
// 请求体与上游响应体中的哨兵字符串不出现在审计事件序列化结果中。
func TestGateway_哨兵_请求与响应原文不进入审计事件(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		proto  domain.Protocol
		path   string
		body   func(payload string) []byte
		upResp func() string
	}{
		{
			"systemone",
			domain.ProtocolSystemOne,
			"/v1/systemone",
			func(payload string) []byte {
				return []byte(`{"model":"m","state":"` + payload + ` badword","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
			},
			sentinelSOResponse,
		},
		{
			"decisions",
			domain.ProtocolDecisions,
			"/v1/decisions",
			func(payload string) []byte {
				return []byte(`{"model":"m","input":"` + payload + ` badword","questions":[{"type":"predicate","name":"q1","instructions":"?"}]}`)
			},
			sentinelDECResponse,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// 1. 创建带观察器的 zap logger（捕获所有日志输出）
			zapCore, logs := observer.New(zapcore.DebugLevel)
			logger := zap.New(zapCore)

			// 2. 创建包含哨兵的假上游
			upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
				return 200, tc.upResp()
			}}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					tc.proto: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout:          5e9,
				MaxResponseBytes: 4 << 20,
			}, logger)
			require.NoError(t, err)

			// 3. 创建网关（注入 logger）
			rec := &memRecorder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Recorder:  rec,
				Logger:    logger,
			})
			require.NoError(t, err)

			// 4. 发送含哨兵的请求
			body := tc.body(sentinel)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)

			// 5. 断言审计事件序列化不含哨兵
			events := rec.all()
			require.Len(t, events, 1, "每个请求恰好产生一个审计事件")
			evJSON, err := json.Marshal(events[0])
			require.NoError(t, err)
			assert.NotContains(t, string(evJSON), sentinel,
				"审计事件序列化结果不得包含哨兵（请求原文）")

			// 6. 断言 zap 日志不含哨兵
			for _, entry := range logs.All() {
				assert.NotContains(t, entry.Message, sentinel,
					"zap 日志消息不得包含哨兵：%q", entry.Message)
				for _, f := range entry.Context {
					val := f.String
					assert.NotContains(t, val, sentinel,
						"zap 日志字段 %s 不得包含哨兵", f.Key)
				}
			}
		})
	}
}

// TestGateway_哨兵_模型名净化 验证模型名净化：含哨兵（带空格等不合规字符）的模型名不写入审计事件。
func TestGateway_哨兵_模型名净化(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		proto  domain.Protocol
		path   string
		body   func() []byte
		upResp string
	}{
		{
			"systemone",
			domain.ProtocolSystemOne,
			"/v1/systemone",
			func() []byte {
				return []byte(`{"model":"` + sentinel + ` with space","state":"badword content","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
			},
			`{"model":"m","answers":{"q1":{"type":"noul","noul":0.1}},"usage":{"input_tokens":10,"output_tokens":5}}`,
		},
		{
			"decisions",
			domain.ProtocolDecisions,
			"/v1/decisions",
			func() []byte {
				return []byte(`{"model":"` + sentinel + ` with space","input":"badword content","questions":[{"type":"predicate","name":"q1","instructions":"?"}]}`)
			},
			`{"model":"m","answers":[{"type":"predicate","name":"q1","probability":0.1}],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
				return 200, tc.upResp
			}}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					tc.proto: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout:          5e9,
				MaxResponseBytes: 4 << 20,
			}, nil)
			require.NoError(t, err)

			rec := &memRecorder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Recorder:  rec,
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(tc.body())))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)

			events := rec.all()
			require.Len(t, events, 1)
			ev := events[0]

			// 模型名中含空格 → 被净化，不写入事件
			assert.Empty(t, ev.UpstreamModel,
				"含不合规字符的模型名不写入审计事件")

			// 整体序列化也不含哨兵
			evJSON, _ := json.Marshal(ev)
			assert.NotContains(t, string(evJSON), sentinel,
				"哨兵（带空格模型名）不出现在审计序列化")
		})
	}
}

// TestGateway_哨兵_降级响应不含原文 验证降级响应不回显上游或请求原文。
func TestGateway_哨兵_降级响应不含原文(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		proto domain.Protocol
		path  string
		body  func() []byte
	}{
		{
			"systemone",
			domain.ProtocolSystemOne,
			"/v1/systemone",
			func() []byte {
				return []byte(`{"model":"m","state":"` + sentinel + ` badword","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
			},
		},
		{
			"decisions",
			domain.ProtocolDecisions,
			"/v1/decisions",
			func() []byte {
				return []byte(`{"model":"m","input":"` + sentinel + ` badword","questions":[{"type":"predicate","name":"q1","instructions":"?"}]}`)
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// 上游返回含哨兵的 500 响应
			upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
				return 500, `{"error":"` + sentinel + `"}`
			}}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					tc.proto: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout:          5e9,
				MaxResponseBytes: 4 << 20,
			}, nil)
			require.NoError(t, err)

			rec := &memRecorder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Recorder:  rec,
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(tc.body())))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)

			// 降级响应（open 策略：安全响应或 5xx，但不含原文）
			responseBody := w.Body.String()
			assert.NotContains(t, responseBody, sentinel,
				"降级响应不得回显上游或请求原文")

			// 审计事件不含哨兵
			events := rec.all()
			require.Len(t, events, 1)
			evJSON, _ := json.Marshal(events[0])
			assert.NotContains(t, string(evJSON), sentinel,
				"审计事件不含哨兵")
		})
	}
}

// TestGateway_哨兵_trace_id净化 验证非法 trace id 不写入审计事件（G4）。
func TestGateway_哨兵_trace_id净化(t *testing.T) {
	t.Parallel()
	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: newTestSnapshot(t),
		Recorder:  rec,
	})
	require.NoError(t, err)

	// 在 HTTP 头中传入含哨兵的非法 trace id
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(trace.HeaderName, sentinel+" invalid trace")
	// 不用 trace.WithContext，让中间件行为由 traceID 判断
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)

	// 路由器 audit.Event.Normalize 会将非法 trace id 置空
	events := rec.all()
	for _, ev := range events {
		assert.NotContains(t, ev.TraceID, sentinel, "非法 trace id 不写入审计事件")
	}
}
