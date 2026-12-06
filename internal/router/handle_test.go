package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapter/adaptertest/fakeadapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/upstream"
)

const (
	testTrace = "trace-0001"
	sentinel  = "SENTINEL-RAW-7f3a"
)

// ---- 测试替身 ----

// protoRemap 把合成协议 "fake" 映射到问题档案已知的 systemone，使真实快照的档案集可用于合成协议。
type protoRemap struct{ adapter.SafeValues }

func (r protoRemap) SafeValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	if p == fakeadapter.Protocol {
		p = domain.ProtocolSystemOne
	}
	return r.SafeValues.SafeValue(p, q)
}

// testAdapter 包装 fakeadapter，使其读取 systemone 协议下声明的安全值。
type testAdapter struct{ *fakeadapter.Adapter }

func (a testAdapter) CanBypass(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) adapter.Bypass {
	return a.Adapter.CanBypass(req, protoRemap{safe}, min)
}

func (a testAdapter) SafeResponse(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) ([]byte, error) {
	return a.Adapter.SafeResponse(req, protoRemap{safe}, min)
}

// brokenSafeAdapter 声称可短路，却无法生成安全响应（模拟插件内部不一致）。
type brokenSafeAdapter struct{ testAdapter }

func (brokenSafeAdapter) SafeResponse(*domain.ParsedRequest, adapter.SafeValues, fixture.Level) ([]byte, error) {
	return nil, adapter.ErrCannotBypass
}

type upstreamCall struct {
	protocol domain.Protocol
	body     []byte
	meta     upstream.Meta
}

// fakeUpstream 记录调用，并按 respond 或固定的 resp/err 应答。
type fakeUpstream struct {
	mu      sync.Mutex
	calls   []upstreamCall
	resp    upstream.Response
	err     error
	respond func(body []byte) upstream.Response
}

func (f *fakeUpstream) Do(_ context.Context, p domain.Protocol, body []byte, meta upstream.Meta) (upstream.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, upstreamCall{protocol: p, body: append([]byte(nil), body...), meta: meta})
	f.mu.Unlock()
	if f.err != nil {
		return f.resp, f.err
	}
	if f.respond != nil {
		return f.respond(body), nil
	}
	return f.resp, nil
}

func (f *fakeUpstream) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type recorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *recorder) Emit(e audit.Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *recorder) all() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Event(nil), r.events...)
}

// fakeCustomizer 用合成协议插件做真实的注入与剥离，便于端到端地检验编排。
type fakeCustomizer struct {
	codes     []string
	skipped   []string
	results   []audit.QuestionResult
	planErr   error
	resolvErr error

	mu                       sync.Mutex
	planCalls, resolveCalls  int
	lastSnap                 *snapshot.Snapshot
	lastOriginal, lastPlanRq *domain.ParsedRequest
}

func (c *fakeCustomizer) Plan(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (router.Plan, error) {
	c.mu.Lock()
	c.planCalls++
	c.lastSnap = snap
	c.mu.Unlock()
	if c.planErr != nil {
		return router.Plan{}, c.planErr
	}
	specs := make([]domain.QuestionSpec, 0, len(c.codes))
	for _, code := range c.codes {
		specs = append(specs, domain.QuestionSpec{Code: code, Kind: domain.KindBinary, Instructions: "判定"})
	}
	injected, err := ad.Inject(req, specs)
	if err != nil {
		return router.Plan{}, err
	}
	return router.Plan{Request: injected, Injected: c.codes, Skipped: c.skipped}, nil
}

func (c *fakeCustomizer) Resolve(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, plan router.Plan, upstreamBody []byte) (router.Resolution, error) {
	c.mu.Lock()
	c.resolveCalls++
	c.lastOriginal, c.lastPlanRq = original, plan.Request
	c.mu.Unlock()
	if c.resolvErr != nil {
		return router.Resolution{}, c.resolvErr
	}
	out, err := ad.Assemble(plan.Request, upstreamBody, nil)
	if err != nil {
		return router.Resolution{}, err
	}
	return router.Resolution{Body: out, Results: c.results}, nil
}

// ---- 夹具 ----

const defaultQuestions = `[` +
	`{"id":"q1","type":"binary"},` +
	`{"id":"q2","type":"categorical","options":["a","b"]},` +
	`{"id":"q3","type":"ordinal","levels":3}]`

func requestBody(text string, questions string) []byte {
	b, _ := json.Marshal(map[string]any{"model": "m", "state": map[string]any{"text": text}})
	s := strings.TrimSuffix(string(b), "}") + `,"questions":` + questions + `}`
	return []byte(s)
}

func newSnapshots(t *testing.T) *snapshot.Holder {
	t.Helper()
	pf := func(f float64) *float64 { return &f }
	lvl := 0
	var h snapshot.Holder
	res := h.TryReplace(1, snapshot.Input{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true, CategoryCode: "fraud"},
		},
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0)}},
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q2", Kind: domain.KindCategorical, Safe: risk.Value{Selected: "a"}},
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q3", Kind: domain.KindOrdinal, Safe: risk.Value{Level: &lvl}},
		},
	})
	require.False(t, res.Failed())
	require.Empty(t, res.Profiles.Excluded)
	return &h
}

type harness struct {
	t       *testing.T
	rt      *router.Router
	cfg     router.Config
	ad      adapter.ProtocolAdapter
	holder  *snapshot.Holder
	up      *fakeUpstream
	rec     *recorder
	cust    *fakeCustomizer
	samp    *stubSampler
	pol     router.PolicyMap
	deps    router.Deps
	clockMu sync.Mutex
	clock   time.Time
}

// upstreamEcho 为（已注入的）请求构造合法的上游响应。
func upstreamEcho(body []byte) (resp upstream.Response) {
	resp = upstream.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		// 请求无法被合成协议解释（未知类型、无法解析）时，上游返回的体。
		Body: []byte(`{"model":"m","answers":[],"usage":{"input_tokens":10,"output_tokens":5}}`),
	}
	defer func() { _ = recover() }() // 合成协议无法为该请求构造响应时保留上面的静态体
	req, err := fakeadapter.New(fakeadapter.Faults{}).Parse(body, testTrace)
	if err != nil || len(req.Questions) == 0 {
		return resp
	}
	built := fakeadapter.Cases().UpstreamResponse(req)
	resp.Body = built
	return resp
}

func newHarness(t *testing.T, opts ...func(*harness)) *harness {
	t.Helper()
	h := &harness{
		t:      t,
		ad:     testAdapter{fakeadapter.New(fakeadapter.Faults{})},
		holder: newSnapshots(t),
		up:     &fakeUpstream{respond: upstreamEcho},
		rec:    &recorder{},
		cust:   &fakeCustomizer{},
		samp:   &stubSampler{},
		pol:    router.PolicyMap{},
		clock:  time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC),
	}
	for _, o := range opts {
		o(h)
	}
	rt, err := router.New(h.cfg)
	require.NoError(t, err)
	h.rt = rt
	h.deps = router.Deps{
		Snapshots:  h.holder,
		Upstream:   h.up,
		Sampler:    h.samp,
		Recorder:   h.rec,
		Customizer: h.cust,
		Policies:   func(*snapshot.Snapshot) router.CategoryPolicies { return h.pol },
		Now: func() time.Time {
			h.clockMu.Lock()
			defer h.clockMu.Unlock()
			h.clock = h.clock.Add(25 * time.Millisecond)
			return h.clock
		},
	}
	return h
}

func (h *harness) request(body []byte) router.Request {
	h.t.Helper()
	parsed, err := h.ad.Parse(body, testTrace)
	require.NoError(h.t, err)
	return router.Request{
		Adapter: h.ad,
		Parsed:  parsed,
		Header:  http.Header{"Content-Type": {"application/json"}},
	}
}

func (h *harness) handle(body []byte) router.Outcome {
	h.t.Helper()
	return h.rt.Handle(context.Background(), h.request(body), h.deps)
}

func answerIDs(t *testing.T, body []byte) []string {
	t.Helper()
	var env struct {
		Answers []struct {
			ID string `json:"id"`
		} `json:"answers"`
	}
	require.NoError(t, json.Unmarshal(body, &env))
	ids := make([]string, 0, len(env.Answers))
	for _, a := range env.Answers {
		ids = append(ids, a.ID)
	}
	return ids
}

func onlyEvent(t *testing.T, r *recorder) audit.Event {
	t.Helper()
	evs := r.all()
	require.Len(t, evs, 1, "每个请求恰好产生一个审计事件")
	return evs[0]
}

func hitBody() []byte   { return requestBody("请检查 badword 内容", defaultQuestions) }
func cleanBody() []byte { return requestBody("你好，今天天气不错", defaultQuestions) }
func withCust(codes ...string) func(*harness) {
	return func(h *harness) { h.cust.codes = codes }
}

// ---- 未就绪 ----

func TestHandle_无快照返回未就绪且不放行(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.holder = &snapshot.Holder{} })

	out := h.handle(cleanBody())

	assert.True(t, out.NotReady)
	assert.Equal(t, 503, out.Response.Status)
	assert.Equal(t, 0, h.up.callCount(), "未就绪不得放行到上游")
	assert.Empty(t, h.rec.all(), "未就绪没有合法的路由状态，不写审计事件")
	assert.EqualValues(t, 1, h.rt.Stats().NotReady)
	assert.Nil(t, out.Event)
}

// ---- 短路 ----

func TestHandle_未命中且可短路返回安全响应且不调用上游(t *testing.T) {
	h := newHarness(t)

	out := h.handle(cleanBody())

	assert.Equal(t, domain.RouteMissBypass, out.State)
	assert.Empty(t, out.Reason)
	assert.False(t, out.UpstreamCalled)
	assert.Equal(t, 0, h.up.callCount())
	assert.Equal(t, 200, out.Response.Status)
	assert.Equal(t, "application/json", out.Response.Header.Get("Content-Type"))
	assert.Equal(t, []string{"q1", "q2", "q3"}, answerIDs(t, out.Response.Body))
	var env struct {
		Usage map[string]int `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(out.Response.Body, &env))
	assert.Equal(t, map[string]int{"input_tokens": 0, "output_tokens": 0}, env.Usage, "短路响应的 usage 为零值")

	ev := onlyEvent(t, h.rec)
	assert.Equal(t, domain.RouteMissBypass, ev.RouteState)
	assert.Equal(t, audit.TierShort, ev.RetentionTier)
	assert.Empty(t, ev.UpstreamModel, "未调用上游")
	assert.False(t, ev.Fallback)
	require.NotNil(t, out.Event)
	assert.Equal(t, ev, *out.Event)
}

func TestHandle_短路响应与插件生成一致(t *testing.T) {
	h := newHarness(t)
	req := h.request(cleanBody())
	want, err := h.ad.SafeResponse(req.Parsed, h.holder.Load().SafeValues(), fixture.LevelDocDerived)
	require.NoError(t, err)

	out := h.rt.Handle(context.Background(), req, h.deps)

	assert.Equal(t, want, out.Response.Body)
}

// ---- 命中、采样与注入 ----

func TestHandle_命中规则调用上游并注入且响应剥离注入题(t *testing.T) {
	h := newHarness(t, withCust("fraud", "spam"))

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteHitUpstream, out.State)
	assert.True(t, out.UpstreamCalled)
	require.Equal(t, 1, h.up.callCount())
	sent := string(h.up.calls[0].body)
	assert.Contains(t, sent, "__delens_fraud")
	assert.Contains(t, sent, "__delens_spam")
	assert.Equal(t, fakeadapter.Protocol, h.up.calls[0].protocol)
	assert.Equal(t, testTrace, h.up.calls[0].meta.TraceID)
	assert.Equal(t, "application/json", h.up.calls[0].meta.Header.Get("Content-Type"))

	assert.Equal(t, 200, out.Response.Status)
	assert.Equal(t, []string{"q1", "q2", "q3"}, answerIDs(t, out.Response.Body), "调用方答案按原序，注入题被剥离")
	assert.NotContains(t, string(out.Response.Body), "__delens_")
	assert.Equal(t, 1, h.cust.planCalls)
	assert.Equal(t, 1, h.cust.resolveCalls)
	assert.Same(t, h.holder.Load(), h.cust.lastSnap, "同一请求使用同一份快照")

	assert.Equal(t, []string{"r-bad"}, out.MatchedRuleIDs)
	assert.Equal(t, []string{"fraud", "spam"}, out.CategoryCodes, "命中关联分类与注入分类的并集，按首次出现排序")
	assert.False(t, out.Fallback)
	assert.Equal(t, 0, h.samp.calls, "命中不消耗采样器")
}

func TestHandle_命中事件字段(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.cust.results = []audit.QuestionResult{{Code: "fraud", Kind: domain.KindBinary, SourceType: "binary", Triggered: true}}

	out := h.handle(hitBody())

	ev := onlyEvent(t, h.rec)
	assert.Equal(t, testTrace, ev.TraceID)
	assert.Equal(t, fakeadapter.Protocol, ev.Protocol)
	assert.Equal(t, domain.RouteHitUpstream, ev.RouteState)
	assert.Equal(t, []string{"r-bad"}, ev.MatchedRuleIDs)
	assert.Equal(t, []string{"fraud"}, ev.CategoryCodes)
	assert.Equal(t, h.cust.results, ev.QuestionResults)
	assert.Equal(t, "m", ev.UpstreamModel)
	assert.Equal(t, 25, ev.LatencyMS, "延迟取自注入的时钟")
	assert.Equal(t, audit.TierLong, ev.RetentionTier)
	assert.False(t, ev.CreatedAt.IsZero())
	assert.Equal(t, ev, *out.Event)
}

func TestHandle_盲测采样注入分类(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.samp.hit = true

	out := h.handle(cleanBody())

	assert.Equal(t, domain.RouteMissSampledUpstream, out.State)
	assert.Equal(t, 1, h.samp.calls)
	require.Equal(t, 1, h.up.callCount())
	assert.Contains(t, string(h.up.calls[0].body), "__delens_fraud")
	assert.Equal(t, []string{"q1", "q2", "q3"}, answerIDs(t, out.Response.Body))
	assert.Empty(t, out.MatchedRuleIDs)
	assert.Equal(t, []string{"fraud"}, out.CategoryCodes)
	assert.Equal(t, audit.TierShort, onlyEvent(t, h.rec).RetentionTier)
}

func TestHandle_分类被跳过时记原因码并长期保留(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.cust.skipped = []string{"spam"}
	h.samp.hit = true

	out := h.handle(cleanBody())

	assert.Equal(t, domain.RouteMissSampledUpstream, out.State)
	assert.Equal(t, domain.ReasonInjectionSkipped, out.Reason)
	ev := onlyEvent(t, h.rec)
	assert.Equal(t, domain.ReasonInjectionSkipped, ev.RouteReason)
	assert.Equal(t, audit.TierLong, ev.RetentionTier, "INJECTION_SKIPPED 按长期事件保留（OD-05）")
}

func TestHandle_默认的空操作定制器原样转发(t *testing.T) {
	h := newHarness(t)
	h.deps.Customizer = nil
	raw := hitBody()

	out := h.handle(raw)

	assert.Equal(t, domain.RouteHitUpstream, out.State)
	require.Equal(t, 1, h.up.callCount())
	assert.Equal(t, raw, h.up.calls[0].body, "空操作定制器不改写请求")
	assert.Equal(t, h.up.respond(raw).Body, out.Response.Body, "空操作定制器不改写响应")
	assert.Empty(t, out.CategoryCodes[1:], "没有注入分类")
}

func TestNopCustomizer_契约(t *testing.T) {
	ad := fakeadapter.New(fakeadapter.Faults{})
	req, err := ad.Parse(cleanBody(), testTrace)
	require.NoError(t, err)

	plan, err := router.NopCustomizer{}.Plan(ad, req, nil)
	require.NoError(t, err)
	assert.Nil(t, plan.Request, "NopCustomizer 返回 nil Request 以表示不改写原请求（约定见 Plan.Request 注释）")
	assert.Empty(t, plan.Injected)
	assert.Empty(t, plan.Skipped)

	res, err := router.NopCustomizer{}.Resolve(ad, req, plan, []byte(`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, []byte(`{"a":1}`), res.Body)
	assert.Empty(t, res.Results)
}

// ---- 转发与透传 ----

func TestHandle_不可短路的转发原因(t *testing.T) {
	tests := []struct {
		name       string
		body       []byte
		cfg        router.Config
		wantReason domain.RouteReason
	}{
		{"安全值未声明", requestBody("你好", `[{"id":"q9","type":"binary"}]`), router.Config{}, domain.ReasonSafeValueUndeclared},
		{"未知问题类型", requestBody("你好", `[{"id":"q1","type":"exotic"}]`), router.Config{}, domain.ReasonUnknownQuestionType},
		{"不支持的特性（流式）", []byte(`{"model":"m","state":"x","stream":true,"questions":[{"id":"q1","type":"binary"}]}`), router.Config{}, domain.ReasonUnsupportedFeature},
		{"无法解析", []byte(`{"model":"m","state":"x"}`), router.Config{}, domain.ReasonUnparseable},
		{"抽取被截断", requestBody(strings.Repeat("a", 70000), defaultQuestions), router.Config{}, domain.ReasonExtractTruncated},
		{"fixture 等级不足 min_level", cleanBody(), router.Config{MinLevel: fixture.LevelCaptured}, domain.ReasonUnknownQuestionType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, withCust("fraud"), func(h *harness) { h.cfg = tt.cfg })
			raw := tt.body

			out := h.handle(raw)

			assert.Equal(t, domain.RouteMissForward, out.State)
			assert.Equal(t, tt.wantReason, out.Reason)
			require.Equal(t, 1, h.up.callCount())
			assert.Equal(t, raw, h.up.calls[0].body, "转发不改写请求")
			assert.Equal(t, 0, h.cust.planCalls, "MISS_FORWARD 不注入")
			assert.Equal(t, h.up.respond(raw).Body, out.Response.Body, "未注入时上游响应原样返回")
			ev := onlyEvent(t, h.rec)
			assert.Equal(t, domain.RouteMissForward, ev.RouteState)
			assert.Equal(t, tt.wantReason, ev.RouteReason)
			assert.Equal(t, audit.TierShort, ev.RetentionTier)
		})
	}
}

func TestHandle_命中但请求透传时调用上游且不注入(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	raw := []byte(`{"model":"m","state":{"text":"badword"},"stream":true,"questions":[{"id":"q1","type":"binary"}]}`)

	out := h.handle(raw)

	assert.Equal(t, domain.RouteHitUpstream, out.State)
	assert.Equal(t, domain.ReasonUnsupportedFeature, out.Reason)
	assert.Equal(t, 0, h.cust.planCalls, "透传请求即使命中也不注入")
	assert.Equal(t, 0, h.cust.resolveCalls)
	require.Equal(t, 1, h.up.callCount())
	assert.Equal(t, raw, h.up.calls[0].body)
	assert.Equal(t, []string{"r-bad"}, out.MatchedRuleIDs)
	assert.Equal(t, []string{"fraud"}, out.CategoryCodes, "关联分类仍写入事件")
}

func TestHandle_命中且抽取被截断时仍是HIT并附带原因(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	raw := requestBody("badword "+strings.Repeat("a", 70000), defaultQuestions)

	out := h.handle(raw)

	assert.Equal(t, domain.RouteHitUpstream, out.State)
	assert.Equal(t, domain.ReasonExtractTruncated, out.Reason)
	assert.Equal(t, 1, h.cust.planCalls, "截断的命中请求仍注入")
}

func TestHandle_插件声称可短路却无法生成安全响应时转发而不放行(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.ad = brokenSafeAdapter{testAdapter{fakeadapter.New(fakeadapter.Faults{})}} })

	out := h.handle(cleanBody())

	assert.Equal(t, domain.RouteMissForward, out.State)
	assert.Equal(t, domain.ReasonSafeValueUndeclared, out.Reason)
	assert.Equal(t, 1, h.up.callCount())
}

// ---- 降级 ----

func fallbackErr(kind upstream.Kind) error { return &upstream.Error{Kind: kind} }

func TestHandle_上游失败按分类策略降级(t *testing.T) {
	fallbackKinds := []upstream.Kind{
		upstream.KindTimeout, upstream.KindNetwork, upstream.KindStatus5xx, upstream.KindStatus429, upstream.KindAuth,
		upstream.KindOversize, upstream.KindNotJSON, upstream.KindUnexpectedStatus, upstream.KindNotConfigured,
	}
	tests := []struct {
		name      string
		body      []byte
		policies  router.PolicyMap
		injected  []string
		def       router.Policy
		wantOpen  bool // true：返回安全响应；false：返回协议风格 5xx
		wantCodes []string
	}{
		{"命中分类 open→安全响应", hitBody(), router.PolicyMap{"fraud": router.PolicyOpen}, nil, router.PolicyClose, true, []string{"fraud"}},
		{"命中分类 close→5xx", hitBody(), router.PolicyMap{"fraud": router.PolicyClose}, nil, router.PolicyOpen, false, []string{"fraud"}},
		{"注入分类 close 与命中分类 open 并存→close", hitBody(), router.PolicyMap{"fraud": router.PolicyOpen, "spam": router.PolicyClose}, []string{"spam"}, router.PolicyOpen, false, []string{"fraud", "spam"}},
		{"全部 open→安全响应", hitBody(), router.PolicyMap{"fraud": router.PolicyOpen, "spam": router.PolicyOpen}, []string{"spam"}, router.PolicyClose, true, []string{"fraud", "spam"}},
		{"无关联分类取全局默认 open", requestBody("干净", defaultQuestions), router.PolicyMap{}, nil, router.PolicyOpen, true, nil},
		{"无关联分类取全局默认 close", requestBody("干净", defaultQuestions), router.PolicyMap{}, nil, router.PolicyClose, false, nil},
		{"open 但缺少问题档案→协议错误响应", requestBody("badword", `[{"id":"q9","type":"binary"}]`), router.PolicyMap{"fraud": router.PolicyOpen}, nil, router.PolicyOpen, false, []string{"fraud"}},
	}
	for _, tt := range tests {
		for _, kind := range fallbackKinds {
			t.Run(tt.name+"/"+string(kind), func(t *testing.T) {
				h := newHarness(t, func(h *harness) {
					h.pol, h.cfg.DefaultPolicy = tt.policies, tt.def
					h.up.err = fallbackErr(kind)
					h.cust.codes = tt.injected
					h.samp.hit = len(tt.wantCodes) == 0 // 无命中时用采样保证调用上游
				})
				if tt.body == nil {
					t.Fatal("用例缺少请求体")
				}

				out := h.handle(tt.body)

				assert.Equal(t, domain.RouteUpstreamFallback, out.State)
				assert.True(t, out.Fallback)
				assert.Equal(t, string(kind), out.FallbackCause)
				assert.Equal(t, tt.wantCodes, out.CategoryCodes)
				if tt.wantOpen {
					assert.Equal(t, router.PolicyOpen, out.FallbackPolicy)
					assert.Equal(t, 200, out.Response.Status)
					assert.Equal(t, "application/json", out.Response.Header.Get("Content-Type"))
					assert.Equal(t, []string{"q1", "q2", "q3"}, answerIDs(t, out.Response.Body), "Fail-Open 返回调用方原请求的安全响应，不含注入题")
				} else {
					want := h.ad.ErrorResponse(adapter.ErrUpstreamFailure, "")
					assert.Equal(t, want.Status, out.Response.Status)
					assert.GreaterOrEqual(t, out.Response.Status, 500)
					assert.Equal(t, want.Body, out.Response.Body)
				}
				ev := onlyEvent(t, h.rec)
				assert.Equal(t, domain.RouteUpstreamFallback, ev.RouteState)
				assert.True(t, ev.Fallback)
				assert.Equal(t, audit.TierLong, ev.RetentionTier)
			})
		}
	}
}

func TestHandle_降级后的审计事件不含上游响应与请求原文(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.up.err = fallbackErr(upstream.KindStatus5xx)
	h.up.resp = upstream.Response{StatusCode: 500, Body: []byte(sentinel)}

	out := h.handle(requestBody(sentinel+" badword", defaultQuestions))

	raw, err := json.Marshal(out.Event)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), sentinel)
	assert.NotContains(t, string(out.Response.Body), sentinel, "降级响应不得回显上游或请求原文")
}

func TestHandle_透传请求在FailOpen时没有安全响应则返回协议错误(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.pol = router.PolicyMap{"fraud": router.PolicyOpen}
		h.up.err = fallbackErr(upstream.KindTimeout)
	})
	raw := []byte(`{"model":"m","state":{"text":"badword"},"stream":true,"questions":[{"id":"q1","type":"binary"}]}`)

	out := h.handle(raw)

	assert.Equal(t, domain.RouteUpstreamFallback, out.State)
	assert.GreaterOrEqual(t, out.Response.Status, 500)
}

func TestHandle_上游4xx原样回传且不降级(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.up.err = &upstream.Error{Kind: upstream.KindStatus4xx, StatusCode: 422}
	h.up.resp = upstream.Response{
		StatusCode: 422,
		Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After": {"7"}},
		Body:       []byte(`{"detail":"上游校验失败"}`),
	}

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteHitUpstream, out.State, "4xx 不是降级，路由状态保持决策结果")
	assert.False(t, out.Fallback)
	assert.Equal(t, 422, out.Response.Status)
	assert.Equal(t, h.up.resp.Header, out.Response.Header)
	assert.Equal(t, h.up.resp.Body, out.Response.Body)
	assert.Equal(t, 0, h.cust.resolveCalls, "4xx 不经回填处理")
	ev := onlyEvent(t, h.rec)
	assert.False(t, ev.Fallback)
	assert.Equal(t, domain.RouteHitUpstream, ev.RouteState)
	assert.Equal(t, 422, out.UpstreamStatus)
}

func TestHandle_调用方取消不降级且不写响应(t *testing.T) {
	for _, err := range []error{&upstream.Error{Kind: upstream.KindCanceled}, context.Canceled} {
		h := newHarness(t, withCust("fraud"))
		h.up.err = err

		out := h.handle(hitBody())

		assert.True(t, out.Canceled)
		assert.False(t, out.Fallback)
		assert.Zero(t, out.Response.Status, "调用方已离开，不应再写响应")
		assert.Equal(t, domain.RouteHitUpstream, out.State)
		ev := onlyEvent(t, h.rec)
		assert.False(t, ev.Fallback)
		assert.EqualValues(t, 1, h.rt.Stats().Canceled)
	}
}

func TestHandle_无法识别的上游错误按降级处理(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.up.err = assert.AnError })

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteUpstreamFallback, out.State)
	assert.Equal(t, "unknown", out.FallbackCause)
}

func TestHandle_未配置上游客户端按降级处理(t *testing.T) {
	h := newHarness(t)
	h.deps.Upstream = nil

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteUpstreamFallback, out.State)
	assert.Equal(t, string(upstream.KindNotConfigured), out.FallbackCause)
}

func TestHandle_注入计划失败按降级处理且不调用上游(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cust.planErr = assert.AnError })

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteUpstreamFallback, out.State)
	assert.Equal(t, "plan_error", out.FallbackCause)
	assert.Equal(t, 0, h.up.callCount())
	assert.Empty(t, onlyEvent(t, h.rec).UpstreamModel, "没有调用上游")
}

func TestHandle_响应解析失败按降级处理(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cust.resolvErr = assert.AnError })
	h.cust.codes = []string{"fraud"}

	out := h.handle(hitBody())

	assert.Equal(t, domain.RouteUpstreamFallback, out.State)
	assert.Equal(t, "resolve_error", out.FallbackCause)
	assert.Equal(t, 1, h.up.callCount())
	assert.Equal(t, "m", onlyEvent(t, h.rec).UpstreamModel)
}

// ---- 审计与统计 ----

func TestHandle_事件不含请求原文且模型名被净化(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	raw, _ := json.Marshal(map[string]any{
		"model": sentinel + " 带空格的模型名", "state": map[string]any{"text": sentinel + " badword"},
		"questions": json.RawMessage(defaultQuestions),
	})

	out := h.handle(raw)

	ser, err := json.Marshal(out.Event)
	require.NoError(t, err)
	assert.NotContains(t, string(ser), sentinel)
	assert.Empty(t, out.Event.UpstreamModel, "含空格等不合规字符的模型名不写入事件")
}

func TestHandle_合规模型名写入事件(t *testing.T) {
	h := newHarness(t)
	h.samp.hit = true
	h.handle(cleanBody())
	assert.Equal(t, "m", onlyEvent(t, h.rec).UpstreamModel)
}

func TestHandle_没有配置记录器时不崩溃(t *testing.T) {
	h := newHarness(t)
	h.deps.Recorder = nil
	assert.NotPanics(t, func() { h.handle(cleanBody()) })
}

func TestRouter_各路由状态计数(t *testing.T) {
	h := newHarness(t, withCust("fraud"))
	h.handle(cleanBody()) // BYPASS
	h.handle(cleanBody()) // BYPASS
	h.handle(hitBody())   // HIT
	h.samp.hit = true
	h.handle(cleanBody()) // SAMPLED
	h.samp.hit = false
	h.handle(requestBody("x", `[{"id":"q9","type":"binary"}]`)) // FORWARD
	h.up.err = fallbackErr(upstream.KindTimeout)
	h.handle(hitBody()) // FALLBACK

	st := h.rt.Stats()
	assert.EqualValues(t, 2, st.ByState[domain.RouteMissBypass])
	assert.EqualValues(t, 1, st.ByState[domain.RouteHitUpstream])
	assert.EqualValues(t, 1, st.ByState[domain.RouteMissSampledUpstream])
	assert.EqualValues(t, 1, st.ByState[domain.RouteMissForward])
	assert.EqualValues(t, 1, st.ByState[domain.RouteUpstreamFallback])
	assert.EqualValues(t, 0, st.NotReady)
}

func TestRouter_并发处理计数准确(t *testing.T) {
	h := newHarness(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				h.handle(cleanBody())
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 400, h.rt.Stats().ByState[domain.RouteMissBypass])
	assert.Len(t, h.rec.all(), 400)
}

func TestNew_配置校验与默认值(t *testing.T) {
	_, err := router.New(router.Config{})
	assert.NoError(t, err, "零值配置使用默认：doc-derived 与 open")
	_, err = router.New(router.Config{MinLevel: "bogus"})
	assert.Error(t, err)
	_, err = router.New(router.Config{DefaultPolicy: "maybe"})
	assert.Error(t, err)
	_, err = router.New(router.Config{ExtractMaxDepth: -1})
	assert.Error(t, err)
	_, err = router.New(router.Config{ExtractMaxBytes: -1})
	assert.Error(t, err)
}

func TestHandle_自定义抽取深度与字节上限触发截断(t *testing.T) {
	t.Run("自定义最大字节数触发截断禁止短路", func(t *testing.T) {
		h := newHarness(t, func(h *harness) {
			h.cfg.ExtractMaxBytes = 4
		})
		out := h.handle(requestBody("hello-world", `[{"id":"q1","type":"binary"}]`))
		assert.Equal(t, domain.RouteMissForward, out.State)
		assert.Equal(t, domain.ReasonExtractTruncated, out.Reason)
	})
	t.Run("自定义最大深度触发截断禁止短路", func(t *testing.T) {
		h := newHarness(t, func(h *harness) {
			h.cfg.ExtractMaxDepth = 1
		})
		raw := []byte(`{"model":"m","state":{"a":{"b":{"c":"deep"}}},"questions":[{"id":"q1","type":"binary"}]}`)
		out := h.handle(raw)
		assert.Equal(t, domain.RouteMissForward, out.State)
		assert.Equal(t, domain.ReasonExtractTruncated, out.Reason)
	})
}

func TestHandle_快照热更新盲测采样率生效(t *testing.T) {
	h := newHarness(t)
	h.deps.Sampler = nil
	// 初始快照 BlindSampleRate 为 0：未命中时短路。
	out := h.handle(cleanBody())
	assert.Equal(t, domain.RouteMissBypass, out.State)
	assert.Equal(t, 0, h.up.callCount())

	// 热更新快照将 BlindSampleRate 设为 1：未命中时进入盲测采样调用上游。
	require.False(t, h.holder.TryReplace(2, snapshot.Input{
		Rules:           []rules.Definition{{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true}},
		Profiles:        []risk.Profile{{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: new(float64)}}},
		BlindSampleRate: 1.0,
	}).Failed())
	// 仅包含 q1 以便通过 profile 短路条件但被采样命中拦截。
	out = h.handle(requestBody("clean", `[{"id":"q1","type":"binary"}]`))
	assert.Equal(t, domain.RouteMissSampledUpstream, out.State)
	assert.Equal(t, 1, h.up.callCount())

	// 再次热更新调回 0：恢复短路放行，不再调用上游。
	require.False(t, h.holder.TryReplace(3, snapshot.Input{
		Rules:           []rules.Definition{{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true}},
		Profiles:        []risk.Profile{{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: new(float64)}}},
		BlindSampleRate: 0,
	}).Failed())
	out = h.handle(requestBody("clean", `[{"id":"q1","type":"binary"}]`))
	assert.Equal(t, domain.RouteMissBypass, out.State)
	assert.Equal(t, 1, h.up.callCount())
}

func TestHandle_上游响应携带有效Model时优先写入审计UpstreamModel(t *testing.T) {
	h := newHarness(t)
	h.up.respond = func(body []byte) upstream.Response {
		resp := upstreamEcho(body)
		resp.Model = "override-prod-model"
		return resp
	}

	out := h.handle(hitBody())
	assert.Equal(t, domain.RouteHitUpstream, out.State)
	require.NotNil(t, out.Event)
	assert.Equal(t, "override-prod-model", out.Event.UpstreamModel)
}

func TestHandle_策略组覆盖采样率且记录APIKey归属到审计(t *testing.T) {
	h := newHarness(t)
	h.deps.Sampler = nil
	gidFull := int64(5)
	rateFull := 1.0
	require.False(t, h.holder.TryReplace(2, snapshot.Input{
		Rules:           []rules.Definition{{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true}},
		Profiles:        []risk.Profile{{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: new(float64)}}},
		BlindSampleRate: 0.0,
		PolicyGroups: []snapshot.PolicyGroup{
			{ID: gidFull, Name: "全采样组", BlindSampleRate: &rateFull},
		},
	}).Failed())

	ad := h.ad
	parsed, err := ad.Parse(requestBody("clean", `[{"id":"q1","type":"binary"}]`), testTrace)
	require.NoError(t, err)

	out := h.rt.Handle(context.Background(), router.Request{
		Adapter: ad,
		Parsed:  parsed,
		CallerKey: &domain.CallerKeyIdentity{
			ID:            77,
			Name:          "支付网关Key",
			PolicyGroupID: &gidFull,
		},
	}, h.deps)

	assert.Equal(t, domain.RouteMissSampledUpstream, out.State, "策略组盲测采样率=1应覆盖全局0")
	require.NotNil(t, out.Event)
	require.NotNil(t, out.Event.APIKeyID)
	assert.Equal(t, int64(77), *out.Event.APIKeyID)
	assert.Equal(t, "支付网关Key", out.Event.APIKeyName)
}
