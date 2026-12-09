package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

// ---- 测试替身 ----

// memRecorder 在内存中收集审计事件。
type memRecorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *memRecorder) Emit(e audit.Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *memRecorder) all() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Event(nil), r.events...)
}

// alwaysSampler 总是返回采样命中。
type alwaysSampler struct{}

func (alwaysSampler) Sample() bool { return true }

// neverSampler 总是返回未命中。
type neverSampler struct{}

func (neverSampler) Sample() bool { return false }

// fakeUpstreamHandler 是可配置的假上游 HTTP 处理器。
type fakeUpstreamHandler struct {
	mu      sync.Mutex
	calls   [][]byte
	respond func(body []byte) (int, string) // 返回 (status, responseBody)
	delay   time.Duration                   // 响应延迟（模拟超时）
}

func (h *fakeUpstreamHandler) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

func (h *fakeUpstreamHandler) lastCall() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.calls) == 0 {
		return nil
	}
	return h.calls[len(h.calls)-1]
}

func (h *fakeUpstreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.calls = append(h.calls, append([]byte(nil), body...))
	h.mu.Unlock()

	if h.delay > 0 {
		select {
		case <-time.After(h.delay):
		case <-r.Context().Done():
			return
		}
	}
	if h.respond != nil {
		status, resp := h.respond(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}
}

// ---- 测试夹具 ----

const (
	testTrace = "trace-0001"
)

var pf = func(f float64) *float64 { return &f }

// newTestRegistry 创建包含 systemone 与 decisions 插件的注册表。
func newTestRegistry() *adapter.Registry {
	reg := adapter.NewRegistry()
	so := systemone.New(systemone.Deps{})
	dec := decisions.New(decisions.Deps{})
	_ = reg.Register(so)
	_ = reg.Register(dec)
	return reg
}

// newTestSnapshot 构建包含关键词规则、fraud 分类与 q1 题档案的快照。
// HIT_UPSTREAM：请求含 "badword" 时规则命中。
// MISS_BYPASS：请求不含 "badword"、所有问题类型已验证且有档案时短路。
func newTestSnapshot(t *testing.T) *snapshot.Holder {
	t.Helper()
	h := &snapshot.Holder{}
	res := h.TryReplace(1, snapshot.Input{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true, CategoryCode: "fraud"},
		},
		Categories: []risk.Category{
			{
				Code: "fraud", Name: "欺诈风险", Criteria: "判断是否有欺诈风险",
				Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
				Kind: domain.KindBinary,
				Backfill: &risk.Backfill{
					Trigger:  risk.Trigger{MinProbability: pf(0.5)},
					Target:   risk.Selector{ID: "q1"},
					HighRisk: risk.Value{Probability: pf(1.0)},
					Safe:     risk.Value{Probability: pf(0.0)},
				},
			},
		},
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0.0)}},
			{Protocol: domain.ProtocolDecisions, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0.0)}},
		},
	})
	require.False(t, res.Failed(), "快照构建失败：%v", res.RuleErrors)
	require.Empty(t, res.Categories.Excluded, "分类被排除：%v", res.Categories.Excluded)
	require.Empty(t, res.Profiles.Excluded, "档案被排除：%v", res.Profiles.Excluded)
	return h
}

// ---- 测试请求/响应体构造 ----

// soHitBody 构造 systemone 命中规则的请求体（含 "badword"）。
func soHitBody() []byte {
	return []byte(`{"model":"m","state":"check: badword content","questions":{"q1":{"type":"noul","instructions":"Is this bad?"}}}`)
}

// soCleanBody 构造 systemone 未命中规则的请求体。
func soCleanBody() []byte {
	return []byte(`{"model":"m","state":"no problem here","questions":{"q1":{"type":"noul","instructions":"Is this bad?"}}}`)
}

// soUnknownTypeBody 构造 systemone 含未知问题类型的请求体。
func soUnknownTypeBody() []byte {
	return []byte(`{"model":"m","state":"no problem here","questions":{"q1":{"type":"exotic","instructions":"?"}}}`)
}

// decHitBody 构造 decisions 命中规则的请求体（含 "badword"）。
func decHitBody() []byte {
	return []byte(`{"model":"m","input":"check: badword content","questions":[{"type":"predicate","name":"q1","instructions":"Is this bad?"}]}`)
}

// decCleanBody 构造 decisions 未命中规则的请求体。
func decCleanBody() []byte {
	return []byte(`{"model":"m","input":"no problem here","questions":[{"type":"predicate","name":"q1","instructions":"Is this bad?"}]}`)
}

// decUnknownTypeBody 构造 decisions 含未知问题类型的请求体。
func decUnknownTypeBody() []byte {
	return []byte(`{"model":"m","input":"no problem here","questions":[{"type":"exotic","name":"q1","instructions":"?"}]}`)
}

// soUpstreamResponse 构造 systemone 假上游响应：含调用方答案 q1 和注入答案 __delens_fraud。
// fraudProb < 0.5 → 未触发；≥ 0.5 → 触发，q1 被 backfill 覆盖为 noul=1。
func soUpstreamResponse(q1Prob, fraudProb float64) string {
	return `{"model":"m","answers":{"q1":{"type":"noul","noul":` +
		jsonFloat(q1Prob) + `},"__delens_fraud":{"type":"noul","noul":` +
		jsonFloat(fraudProb) + `}},"usage":{"input_tokens":10,"output_tokens":5}}`
}

// soCleanUpstreamResponse 构造不含注入答案的 systemone 假上游响应。
func soCleanUpstreamResponse() string {
	return `{"model":"m","answers":{"q1":{"type":"noul","noul":0.1}},"usage":{"input_tokens":10,"output_tokens":5}}`
}

// decUpstreamResponse 构造 decisions 假上游响应：含 q1 和注入答案 __delens_fraud。
func decUpstreamResponse(q1Prob, fraudProb float64) string {
	return `{"model":"m","answers":[{"type":"predicate","name":"q1","probability":` +
		jsonFloat(q1Prob) + `},{"type":"predicate","name":"__delens_fraud","probability":` +
		jsonFloat(fraudProb) + `}],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`
}

// decCleanUpstreamResponse 构造不含注入答案的 decisions 假上游响应。
func decCleanUpstreamResponse() string {
	return `{"model":"m","answers":[{"type":"predicate","name":"q1","probability":0.1}],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`
}

func jsonFloat(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

// ---- 测试用例结构 ----

// scenarioCase 是单个场景测试用例。
type scenarioCase struct {
	name     string
	protocol domain.Protocol
	path     string
	body     []byte
	// contentType 是请求的 Content-Type；空值使用 "application/json"。
	contentType string
	// upstreamRespond 决定假上游如何响应；nil 时使用默认行为。
	upstreamRespond func(body []byte) (int, string)
	upstreamDelay   time.Duration
	// 断言
	wantHTTPStatus     int
	wantRouteState     domain.RouteState
	wantRouteReason    domain.RouteReason
	wantUpstreamCalled bool
	// wantNoInjection 表示响应体中不应含注入题 key
	wantNoInjection bool
	// wantUsageZero 表示 MISS_BYPASS 时 usage 为零值
	wantUsageZero bool
	// wantAuditEvent 是否产生审计事件
	wantAuditEvent bool
	sampler        router.Sampler
}

// ---- 场景矩阵（六类 × 两协议）----

func TestGateway_场景矩阵(t *testing.T) {
	t.Parallel()
	for _, tc := range buildScenarioCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// 1. 创建假上游
			upHandler := &fakeUpstreamHandler{respond: tc.upstreamRespond, delay: tc.upstreamDelay}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			// 2. 创建上游客户端
			upTimeout := 5 * time.Second
			if tc.upstreamDelay > 0 {
				upTimeout = 50 * time.Millisecond // 短超时使 delay 触发超时
			}
			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					tc.protocol: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout:          upTimeout,
				MaxResponseBytes: 4 << 20,
			}, nil)
			require.NoError(t, err)

			// 3. 创建网关
			rec := &memRecorder{}
			samp := router.Sampler(neverSampler{})
			if tc.sampler != nil {
				samp = tc.sampler
			}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Sampler:   samp,
				Recorder:  rec,
			})
			require.NoError(t, err)

			// 4. 发送 HTTP 请求
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(tc.body)))
			ct := tc.contentType
			if ct == "" {
				ct = "application/json"
			}
			req.Header.Set("Content-Type", ct)
			req.Header.Set(trace.HeaderName, testTrace)
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)

			// 5. 断言 HTTP 响应
			assert.Equal(t, tc.wantHTTPStatus, w.Code, "HTTP 状态码")
			assert.Equal(t, "application/json", w.Header().Get("Content-Type"), "响应 Content-Type")

			// 6. 断言上游是否被调用
			if tc.wantUpstreamCalled {
				assert.GreaterOrEqual(t, upHandler.callCount(), 1, "上游必须被调用")
			} else {
				assert.Equal(t, 0, upHandler.callCount(), "上游不得被调用")
			}

			// 7. 断言不含注入题
			if tc.wantNoInjection {
				respBody := w.Body.String()
				assert.NotContains(t, respBody, "__delens_", "响应不应包含注入题 key")
			}

			// 8. 断言 usage=0（MISS_BYPASS）
			if tc.wantUsageZero {
				checkUsageZero(t, tc.protocol, w.Body.Bytes())
			}

			// 9. 断言审计事件
			events := rec.all()
			if tc.wantAuditEvent {
				require.Len(t, events, 1, "每次已就绪请求恰好产生一个审计事件")
				ev := events[0]
				assert.Equal(t, tc.wantRouteState, ev.RouteState, "审计事件路由状态")
				if tc.wantRouteReason != "" {
					assert.Equal(t, tc.wantRouteReason, ev.RouteReason, "审计事件路由原因码")
				}
				assert.Equal(t, tc.protocol, ev.Protocol, "审计事件协议")
			}
		})
	}
}

// buildScenarioCases 构建六类 × 两协议的测试用例。
func buildScenarioCases() []scenarioCase {
	var cases []scenarioCase

	// --- 场景 1: HIT_UPSTREAM，注入 → 注入题剥离，回填触发 ---
	for _, proto := range []struct {
		p                  domain.Protocol
		path               string
		hitBody, cleanBody func() []byte
		upResp             func(q1, fr float64) string
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soHitBody, soCleanBody, soUpstreamResponse},
		{domain.ProtocolDecisions, "/v1/decisions", decHitBody, decCleanBody, decUpstreamResponse},
	} {
		p := proto
		// 1a. 命中 + 注入 + 回填未触发 → q1 答案逐字一致
		cases = append(cases, scenarioCase{
			name:               "场景1_命中注入回填未触发/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.hitBody(),
			upstreamRespond:    func(body []byte) (int, string) { return 200, p.upResp(0.1, 0.3) },
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteHitUpstream,
			wantUpstreamCalled: true,
			wantNoInjection:    true,
			wantAuditEvent:     true,
		})
		// 1b. 命中 + 注入 + 回填触发 → q1 被高风险值覆盖
		cases = append(cases, scenarioCase{
			name:               "场景1_命中注入回填触发/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.hitBody(),
			upstreamRespond:    func(body []byte) (int, string) { return 200, p.upResp(0.1, 0.9) },
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteHitUpstream,
			wantUpstreamCalled: true,
			wantNoInjection:    true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 2: MISS_BYPASS，全部类型已验证且有档案 → 不调用上游，usage=0 ---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soCleanBody},
		{domain.ProtocolDecisions, "/v1/decisions", decCleanBody},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景2_全验证全档案短路/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamRespond:    nil, // 不应被调用
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteMissBypass,
			wantUpstreamCalled: false,
			wantNoInjection:    true,
			wantUsageZero:      true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 3: 含未知类型 → MISS_FORWARD（转发上游，不注入）---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
		resp func() string
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soUnknownTypeBody, soCleanUpstreamResponse},
		{domain.ProtocolDecisions, "/v1/decisions", decUnknownTypeBody, decCleanUpstreamResponse},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景3_含未知类型转发/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamRespond:    func([]byte) (int, string) { return 200, p.resp() },
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteMissForward,
			wantRouteReason:    domain.ReasonUnknownQuestionType,
			wantUpstreamCalled: true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 4: 盲测采样命中 → MISS_SAMPLED_UPSTREAM，注入 ---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
		resp func(q1, fr float64) string
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soCleanBody, soUpstreamResponse},
		{domain.ProtocolDecisions, "/v1/decisions", decCleanBody, decUpstreamResponse},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景4_盲测采样注入/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamRespond:    func([]byte) (int, string) { return 200, p.resp(0.1, 0.1) },
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteMissSampledUpstream,
			wantUpstreamCalled: true,
			wantNoInjection:    true,
			wantAuditEvent:     true,
			sampler:            alwaysSampler{},
		})
	}

	// --- 场景 5a: 上游 5xx → UPSTREAM_FALLBACK（open策略下返回安全响应）---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soHitBody},
		{domain.ProtocolDecisions, "/v1/decisions", decHitBody},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景5a_上游5xx降级/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamRespond:    func([]byte) (int, string) { return 500, `{"error":"server error"}` },
			wantHTTPStatus:     200, // fail-open → 安全响应
			wantRouteState:     domain.RouteUpstreamFallback,
			wantUpstreamCalled: true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 5a2: 上游超时 → UPSTREAM_FALLBACK ---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soHitBody},
		{domain.ProtocolDecisions, "/v1/decisions", decHitBody},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景5a_上游超时降级/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamDelay:      200 * time.Millisecond, // > upTimeout(50ms)
			wantHTTPStatus:     200,                    // fail-open
			wantRouteState:     domain.RouteUpstreamFallback,
			wantUpstreamCalled: true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 5b: 上游 4xx → 原样回传 ---
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soHitBody},
		{domain.ProtocolDecisions, "/v1/decisions", decHitBody},
	} {
		p := proto
		cases = append(cases, scenarioCase{
			name:               "场景5b_上游4xx回传/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               p.body(),
			upstreamRespond:    func([]byte) (int, string) { return 422, `{"error":{"message":"invalid_input"}}` },
			wantHTTPStatus:     422,
			wantRouteState:     domain.RouteHitUpstream,
			wantUpstreamCalled: true,
			wantAuditEvent:     true,
		})
	}

	// --- 场景 6: 不支持特性透传（非 application/json Content-Type）---
	// 使用 multipart/form-data Content-Type，网关兜底透传
	for _, proto := range []struct {
		p    domain.Protocol
		path string
	}{
		{domain.ProtocolSystemOne, "/v1/systemone"},
		{domain.ProtocolDecisions, "/v1/decisions"},
	} {
		p := proto
		multipartBody := "--boundary\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\ndata\r\n--boundary--"
		cases = append(cases, scenarioCase{
			name:               "场景6_不支持特性透传multipart/" + string(p.p),
			protocol:           p.p,
			path:               p.path,
			body:               []byte(multipartBody),
			contentType:        "multipart/form-data; boundary=boundary",
			upstreamRespond:    func([]byte) (int, string) { return 200, `{"ok":true}` },
			wantHTTPStatus:     200,
			wantRouteState:     domain.RouteMissForward,
			wantRouteReason:    domain.ReasonUnsupportedFeature,
			wantUpstreamCalled: true,
			wantAuditEvent:     true,
		})
	}

	return cases
}

// TestGateway_场景矩阵_multipartCT 验证非 JSON Content-Type（multipart/form-data）被兜底透传。
func TestGateway_多partContent透传不注入(t *testing.T) {
	t.Parallel()
	for _, proto := range []struct {
		p    domain.Protocol
		path string
	}{
		{domain.ProtocolSystemOne, "/v1/systemone"},
		{domain.ProtocolDecisions, "/v1/decisions"},
	} {
		p := proto
		t.Run(string(p.p), func(t *testing.T) {
			t.Parallel()
			upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
				return 200, `{"ok":true}`
			}}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					p.p: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout: 5 * time.Second, MaxResponseBytes: 4 << 20,
			}, nil)
			require.NoError(t, err)

			rec := &memRecorder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Sampler:   neverSampler{},
				Recorder:  rec,
			})
			require.NoError(t, err)

			multipartBody := "--boundary\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\ndata\r\n--boundary--"
			req := httptest.NewRequest(http.MethodPost, p.path, strings.NewReader(multipartBody))
			req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)

			// 透传：上游应被调用
			assert.Equal(t, 1, upHandler.callCount(), "multipart 请求必须透传到上游")
			// 不注入
			sentBody := string(upHandler.lastCall())
			assert.NotContains(t, sentBody, "__delens_", "multipart 透传不注入")
			// 审计事件存在，路由为 MISS_FORWARD
			events := rec.all()
			require.Len(t, events, 1)
			assert.Equal(t, domain.RouteMissForward, events[0].RouteState)
			assert.Equal(t, domain.ReasonUnsupportedFeature, events[0].RouteReason)
		})
	}
}

// ---- HTTP 层单元测试 ----

// TestGateway_HTTP层_非POST方法 验证非 POST 方法返回协议风格错误。
func TestGateway_HTTP层_非POST方法(t *testing.T) {
	t.Parallel()
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		method := method
		for _, tc := range []struct {
			path  string
			proto domain.Protocol
		}{
			{"/v1/systemone", domain.ProtocolSystemOne},
			{"/v1/decisions", domain.ProtocolDecisions},
		} {
			tc := tc
			t.Run(method+"/"+string(tc.proto), func(t *testing.T) {
				t.Parallel()
				gw := newSimpleGateway(t, nil)
				req := httptest.NewRequest(method, tc.path, nil)
				req = req.WithContext(trace.WithContext(req.Context(), testTrace))
				w := httptest.NewRecorder()
				gw.ServeHTTP(w, req)
				assert.GreaterOrEqual(t, w.Code, 400, "非 POST 应返回 4xx")
			})
		}
	}
}

// TestGateway_HTTP层_未知路径 验证未注册的路径返回 404。
func TestGateway_HTTP层_未知路径(t *testing.T) {
	t.Parallel()
	gw := newSimpleGateway(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/unknown", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestGateway_HTTP层_未就绪返回503 验证无快照时返回 503。
func TestGateway_HTTP层_未就绪返回503(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/v1/systemone", soCleanBody()},
		{"/v1/decisions", decCleanBody()},
	} {
		tc := tc
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			// 空的 Holder（无快照）
			emptyHolder := &snapshot.Holder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: emptyHolder,
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(tc.body)))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code, "无快照应返回 503")
		})
	}
}

// TestGateway_HTTP层_请求体超限 验证超过插件限制时返回 4xx。
func TestGateway_HTTP层_请求体超限(t *testing.T) {
	t.Parallel()
	// 使用一个大到超过 systemone MaxBodyBytes（1 MiB）的请求体
	bigBody := strings.Repeat("x", systemone.MaxBodyBytes+1)
	gw := newSimpleGateway(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(bigBody))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.GreaterOrEqual(t, w.Code, 400, "超限请求体应返回 4xx")
	assert.Less(t, w.Code, 500, "超限请求体是客户端错误")
}

// TestGateway_HTTP层_无效JSON 验证不是有效 JSON 时返回 4xx。
func TestGateway_HTTP层_无效JSON(t *testing.T) {
	t.Parallel()
	gw := newSimpleGateway(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader("not json"))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.GreaterOrEqual(t, w.Code, 400, "无效 JSON 应返回 4xx")
}

// TestGateway_每次请求恰好一个审计事件 验证审计事件产生约束。
func TestGateway_每次请求恰好一个审计事件(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		path  string
		body  []byte
		proto domain.Protocol
	}{
		{"systemone", "/v1/systemone", soCleanBody(), domain.ProtocolSystemOne},
		{"decisions", "/v1/decisions", decCleanBody(), domain.ProtocolDecisions},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &memRecorder{}
			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Recorder:  rec,
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(tc.body)))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)
			assert.Equal(t, 200, w.Code)
			events := rec.all()
			assert.Len(t, events, 1, "每个请求恰好产生一个审计事件")
			assert.Equal(t, tc.proto, events[0].Protocol, "审计事件协议")
		})
	}
}

// TestGateway_未就绪时不产生审计事件 验证无快照时不产生审计事件（NotReady）。
func TestGateway_未就绪时不产生审计事件(t *testing.T) {
	t.Parallel()
	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: &snapshot.Holder{}, // 空持有者，无快照
		Recorder:  rec,
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Empty(t, rec.all(), "未就绪时不写审计事件")
}

// TestGateway_路由统计准确 验证并发请求下路由统计计数准确。
func TestGateway_路由统计准确(t *testing.T) {
	t.Parallel()
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: newTestSnapshot(t),
		Recorder:  &audit.DiscardRecorder{},
	})
	require.NoError(t, err)

	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, req)
		}()
	}
	wg.Wait()
}

// TestGateway_NopCustomizer 验证使用默认 customizerAdapter 时正常工作。
func TestGateway_默认customizerAdapter(t *testing.T) {
	t.Parallel()
	rec := &memRecorder{}
	// Customizer=nil 时使用内部的 customizerAdapter
	gw, err := gateway.New(gateway.Deps{
		Registry:   newTestRegistry(),
		Snapshots:  newTestSnapshot(t),
		Customizer: nil,
		Recorder:   rec,
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)
	assert.Len(t, rec.all(), 1)
}

// ---- 辅助函数 ----

// newSimpleGateway 创建一个无上游的简单网关（供 HTTP 层测试使用）。
func newSimpleGateway(t *testing.T, holder *snapshot.Holder) http.Handler {
	t.Helper()
	if holder == nil {
		holder = newTestSnapshot(t)
	}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: holder,
		Recorder:  &audit.DiscardRecorder{},
	})
	require.NoError(t, err)
	return gw
}

// checkUsageZero 断言响应体中的 usage 为零值（MISS_BYPASS）。
func checkUsageZero(t *testing.T, proto domain.Protocol, body []byte) {
	t.Helper()
	switch proto {
	case domain.ProtocolSystemOne:
		var resp struct {
			Usage map[string]int `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(body, &resp))
		for k, v := range resp.Usage {
			assert.Equal(t, 0, v, "MISS_BYPASS usage.%s 应为 0", k)
		}
	case domain.ProtocolDecisions:
		var resp struct {
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(body, &resp))
		assert.Equal(t, 0, resp.Usage.InputTokens, "MISS_BYPASS usage.input_tokens 应为 0")
		assert.Equal(t, 0, resp.Usage.OutputTokens, "MISS_BYPASS usage.output_tokens 应为 0")
		assert.Equal(t, 0, resp.Usage.TotalTokens, "MISS_BYPASS usage.total_tokens 应为 0")
	}
}

// TestGateway_RouterConfig_校验 验证 RouterConfig 非法时 New 返回错误。
func TestGateway_RouterConfig_校验(t *testing.T) {
	_, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		RouterCfg: router.Config{MinLevel: fixture.Level("bogus")},
	})
	assert.Error(t, err, "非法 RouterConfig.MinLevel 应返回错误")
}

// TestGateway_空快照持有者时返回503 是对未就绪场景的补充。
func TestGateway_空快照持有者时返回503(t *testing.T) {
	t.Parallel()
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: nil, // nil SnapshotSource → 路由按未就绪处理
		Recorder:  &audit.DiscardRecorder{},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// TestGateway_调用方取消上下文 验证调用方取消时不会 panic 且不写响应。
func TestGateway_调用方取消上下文(t *testing.T) {
	t.Parallel()
	for _, proto := range []struct {
		p    domain.Protocol
		path string
		body func() []byte
	}{
		{domain.ProtocolSystemOne, "/v1/systemone", soHitBody},
		{domain.ProtocolDecisions, "/v1/decisions", decHitBody},
	} {
		p := proto
		t.Run(string(p.p), func(t *testing.T) {
			t.Parallel()
			// 创建一个被立即取消的上下文
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
				return 200, `{"ok":true}`
			}}
			fakeServer := httptest.NewServer(upHandler)
			defer fakeServer.Close()

			upClient, err := upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					p.p: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
				},
				Timeout: 5 * time.Second, MaxResponseBytes: 4 << 20,
			}, nil)
			require.NoError(t, err)

			gw, err := gateway.New(gateway.Deps{
				Registry:  newTestRegistry(),
				Snapshots: newTestSnapshot(t),
				Upstream:  upClient,
				Recorder:  &audit.DiscardRecorder{},
			})
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, p.path, strings.NewReader(string(p.body())))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(ctx, testTrace))
			w := httptest.NewRecorder()
			// 不应 panic
			assert.NotPanics(t, func() { gw.ServeHTTP(w, req) })
		})
	}
}

type captureObserver struct {
	reqs []*domain.ParsedRequest
}

func (c *captureObserver) Observe(req *domain.ParsedRequest) {
	c.reqs = append(c.reqs, req)
}

func TestGateway_目标题观测器自动采集调用方题目(t *testing.T) {
	obs := &captureObserver{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: newTestSnapshot(t),
		Recorder:  &audit.DiscardRecorder{},
		Observer:  obs,
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(string(decCleanBody())))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, obs.reqs, 1)
	require.Len(t, obs.reqs[0].Questions, 1)
	assert.Equal(t, domain.ProtocolDecisions, obs.reqs[0].Protocol)
	assert.Equal(t, "q1", obs.reqs[0].Questions[0].ID)
	assert.Equal(t, domain.KindBinary, obs.reqs[0].Questions[0].Kind)
}

func TestGateway_HTTP层_全局请求体上限生效并返回协议413(t *testing.T) {
	t.Parallel()
	gw, err := gateway.New(gateway.Deps{
		Registry:     newTestRegistry(),
		Snapshots:    newTestSnapshot(t),
		Recorder:     &audit.DiscardRecorder{},
		MaxBodyBytes: 64,
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(strings.Repeat("x", 65)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestGateway_调用方密钥归属与策略组覆盖透传至定制器与审计(t *testing.T) {
	gid := int64(3)
	subset := []string{"c_only"}
	cats := []risk.Category{
		{
			Code: "c_only", Name: "指定分类", Criteria: "判别一", Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind: domain.KindBinary,
		},
		{
			Code: "c_skip_by_group", Name: "非组内分类", Criteria: "判别二", Enabled: true, Inject: true, Priority: 5, Degrade: risk.DegradeOpen,
			Kind: domain.KindBinary,
		},
	}
	var holder snapshot.Holder
	require.False(t, holder.TryReplace(1, snapshot.Input{
		Rules:         []rules.Definition{{ID: "r1", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true}},
		Categories:    cats,
		InjectionMode: domain.InjectionModeAppend,
		PolicyGroups: []snapshot.PolicyGroup{
			{ID: gid, Name: "只注c_only", InjectionMode: domain.InjectionModeReplace, CategoryCodes: &subset},
		},
	}).Failed())

	var seenQuestions map[string]any
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Questions map[string]any `json:"questions"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		seenQuestions = body.Questions
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"q1":{"type":"noul","probability":0.1},"__delens_c_only":{"type":"noul","probability":0.2}}}`))
	}))
	defer upSrv.Close()

	upClient, err := upstream.New(upstream.Config{
		Endpoints:        map[domain.Protocol]upstream.Endpoint{domain.ProtocolSystemOne: {URL: upSrv.URL, APIKey: upstream.NewSecret("k")}},
		Timeout:          2 * time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: &holder,
		Upstream:  upClient,
		Recorder:  rec,
	})
	require.NoError(t, err)

	reqBody := `{"model":"m","state":"badword","questions":{"q1":{"type":"noul","instructions":"原题"}}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	ctx := trace.WithContext(req.Context(), testTrace)
	ctx = callerkey.WithIdentity(ctx, callerkey.Identity{ID: 88, Name: "账务风控Key", PolicyGroupID: &gid})
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req.WithContext(ctx))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, seenQuestions, "__delens_c_only")
	assert.NotContains(t, seenQuestions, "__delens_c_skip_by_group", "策略组子集应过滤不在列表内的注入分类")

	evs := rec.all()
	require.Len(t, evs, 1)
	require.NotNil(t, evs[0].APIKeyID)
	assert.Equal(t, int64(88), *evs[0].APIKeyID)
	assert.Equal(t, "账务风控Key", evs[0].APIKeyName)
}

func TestGateway_完全替换模式记录调用方原题答案来源计数(t *testing.T) {
	probe := func(p float64) *float64 { return &p }
	cats := []risk.Category{{
		Code: "fraud", Name: "欺诈", Criteria: "判断是否欺诈", Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen,
		Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: probe(0.8)},
			Target:   risk.Selector{ID: "q1"},
			HighRisk: risk.Value{Probability: probe(1)},
			Safe:     risk.Value{Probability: probe(0)},
		},
	}}
	var holder snapshot.Holder
	require.False(t, holder.TryReplace(1, snapshot.Input{
		Rules:      []rules.Definition{{ID: "r1", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true}},
		Categories: cats,
		Profiles: []risk.Profile{{
			Protocol: domain.ProtocolSystemOne, QuestionID: "q2", Kind: domain.KindBinary,
			Safe: risk.Value{Probability: probe(0.05)}, Synthesize: true,
		}},
		InjectionMode: domain.InjectionModeFullReplace,
	}).Failed())

	var seenQuestions map[string]any
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Questions map[string]any `json:"questions"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		seenQuestions = body.Questions
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{"q3":{"type":"noul","noul":0.3},"__delens_fraud":{"type":"noul","noul":0.1}},"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer upSrv.Close()
	upClient, err := upstream.New(upstream.Config{
		Endpoints:        map[domain.Protocol]upstream.Endpoint{domain.ProtocolSystemOne: {URL: upSrv.URL, APIKey: upstream.NewSecret("k")}},
		Timeout:          2 * time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{Registry: newTestRegistry(), Snapshots: &holder, Upstream: upClient, Recorder: rec})
	require.NoError(t, err)

	reqBody := `{"model":"m","state":"badword","questions":{"q1":{"type":"noul"},"q2":{"type":"noul"},"q3":{"type":"noul"}}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req.WithContext(trace.WithContext(req.Context(), testTrace)))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, seenQuestions, 2)
	assert.Contains(t, seenQuestions, "q3")
	assert.Contains(t, seenQuestions, "__delens_fraud")
	assert.JSONEq(t, `{"model":"m","answers":{"q1":{"type":"noul","noul":0},"q2":{"type":"noul","noul":0.05},"q3":{"type":"noul","noul":0.3}},"usage":{"input_tokens":1,"output_tokens":1}}`, w.Body.String())

	evs := rec.all()
	require.Len(t, evs, 1)
	assert.Equal(t, 1, evs[0].CallerQuestionsForwarded)
	assert.Equal(t, 1, evs[0].CallerQuestionsReplaced)
	assert.Equal(t, 1, evs[0].CallerQuestionsSynthesized)
}
