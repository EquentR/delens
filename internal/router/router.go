package router

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/custom"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/extract"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/telemetry"
	"github.com/EquentR/delens/internal/upstream"
)

// Config 是路由的静态配置。零值字段使用默认值。
type Config struct {
	// MinLevel 是 fixtures.min_level（OD-10），默认 doc-derived。
	MinLevel fixture.Level
	// DefaultPolicy 是没有关联分类时的全局降级策略（OD-06），默认 open。
	DefaultPolicy Policy
	// ExtractMaxDepth 是载荷抽取最大递归深度，零值使用 extract 默认（16）。
	ExtractMaxDepth int
	// ExtractMaxBytes 是载荷抽取最大扫描字节数，零值使用 extract 默认（64 KiB）。
	ExtractMaxBytes int
}

// Request 是交给路由的一次请求：已通过插件 Parse 的结果与调用方请求头。
// 本地拒绝（体积超限、非 JSON、trace id 非法）发生在 Parse，不进入路由。
type Request struct {
	// Adapter 是该请求协议对应的插件，必须非 nil。
	Adapter adapter.ProtocolAdapter
	// Parsed 是 Adapter.Parse 的结果，必须非 nil。
	Parsed *domain.ParsedRequest
	// Header 是调用方的请求头，仅用于转发 Content-Type 与 Accept（由 upstream 白名单过滤），可为 nil。
	Header http.Header
	// CallerKey 是已鉴权调用方 API Key 身份（可选）；为 nil 表示未走调用方鉴权。
	CallerKey *domain.CallerKeyIdentity
}

// Upstream 是路由对决策上游客户端的要求，由消费方定义；*upstream.Client 满足它。
type Upstream interface {
	Do(ctx context.Context, protocol domain.Protocol, body []byte, meta upstream.Meta) (upstream.Response, error)
}

// SnapshotSource 提供当前快照；*snapshot.Holder 满足它。Load 返回 nil 表示尚无可用快照。
type SnapshotSource interface {
	Load() *snapshot.Snapshot
}

// PolicySource 返回某份快照对应的分类降级策略。装配层把快照的分类索引适配为 CategoryPolicies，
// 以保证同一请求的匹配、注入与降级使用同一份快照。nil 表示没有分类策略，一律取全局默认。
type PolicySource func(snap *snapshot.Snapshot) CategoryPolicies

// QuestionObserver 异步记录调用方请求中的目标题结构元数据（严禁包含原文，ADR-0010）。
// *store.QuestionObserver 满足该接口。
type QuestionObserver interface {
	Observe(req *domain.ParsedRequest)
}

// PayloadCapturer 在显式开启“命中分类阈值留存原文”且本次请求有分类触发时，
// 异步留存原始请求体到独立表（永不阻塞主链路，默认关闭）。
type PayloadCapturer interface {
	Capture(traceID string, protocol domain.Protocol, createdAt time.Time, rawBody []byte)
}

// Deps 是 Handle 的协作者。
type Deps struct {
	// Snapshots 必须提供；为 nil 或返回 nil 时按“未就绪”处理。
	Snapshots SnapshotSource
	// Upstream 是决策上游客户端；为 nil 时需要调用上游的请求按 not_configured 降级。
	Upstream Upstream
	// Sampler 是盲测采样器；为 nil 表示不采样。
	Sampler Sampler
	// Recorder 接收审计事件；为 nil 时丢弃。
	Recorder audit.Recorder
	// Observer 异步去重采集调用方目标题结构元数据；为 nil 时不采集。
	Observer QuestionObserver
	// PayloadCapturer 在全局开关开启且分类触发阈值时异步留存完整请求体；为 nil 时不留存。
	PayloadCapturer PayloadCapturer
	// TelemetryExporter 异步将审计事件及可选载荷外发至 OTLP 或 Langfuse；为 nil 时不外发。
	TelemetryExporter telemetry.Exporter
	// Customizer 负责注入、响应解析与回填；为 nil 时使用 NopCustomizer。
	Customizer Customizer
	// Policies 提供分类降级策略；为 nil 时取全局默认。
	Policies PolicySource
	// Now 提供当前时间（用于延迟与事件时间）；为 nil 时用 time.Now。
	Now func() time.Time
}

// Response 是返回给调用方的协议响应。Status 为 0 表示不应写响应（调用方已取消）。
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Outcome 是 Handle 的结果。
type Outcome struct {
	// Response 是应返回给调用方的响应。
	Response Response
	// Decision 是 Decide 的原始决策（降级前）。
	Decision Decision
	// State 与 Reason 是最终路由状态与原因码：上游失败降级时 State 为 UPSTREAM_FALLBACK；
	// 分类被预算跳过时 Reason 为 INJECTION_SKIPPED（保证长期保留，OD-05）。
	State  domain.RouteState
	Reason domain.RouteReason
	// MatchedRuleIDs 是命中的规则 id；MatchedRulePatterns 是对应的规则词快照；
	// CategoryCodes 是命中规则关联分类与实际注入分类的并集。没有时为 nil。
	MatchedRuleIDs      []string
	MatchedRulePatterns []string
	CategoryCodes       []string
	// Fallback 表示本次发生了降级；FallbackCause 是固定的原因标记（上游错误分类的字符串、
	// plan_error、resolve_error、unknown），FallbackPolicy 是聚合后的降级策略。
	Fallback       bool
	FallbackCause  string
	FallbackPolicy Policy
	// UpstreamCalled 表示实际向上游发出了请求；UpstreamStatus 是收到的上游状态码（没有则为 0）。
	UpstreamCalled bool
	UpstreamStatus int
	// Canceled 表示调用方在上游调用期间取消了请求：不降级、不写响应。
	Canceled bool
	// NotReady 表示没有可用快照，Response 为协议的 503 错误，不产生审计事件。
	NotReady bool
	// Event 是已发给 Recorder 的审计事件（保留层级已推导）；未就绪时为 nil。
	Event *audit.Event

	// results 是 Customizer 给出的分类结果摘要，仅用于构造审计事件。
	results []audit.QuestionResult
}

// Stats 是路由的读取用计数（原子计数，仅供内部查看，不作为对外指标）。
type Stats struct {
	// ByState 是各路由状态的处理次数（降级请求只计入 UPSTREAM_FALLBACK）。
	ByState map[domain.RouteState]uint64
	// NotReady 是因无快照而返回 503 的次数；Canceled 是调用方取消的次数（同时计入其路由状态）。
	NotReady uint64
	Canceled uint64
}

var allStates = [...]domain.RouteState{
	domain.RouteHitUpstream, domain.RouteMissSampledUpstream, domain.RouteMissBypass,
	domain.RouteMissForward, domain.RouteUpstreamFallback,
}

const maxRateSamplers = 256

// Router 编排一次请求的路由：抽取、匹配、决策、调用上游、降级与审计。可被并发使用。
type Router struct {
	cfg          Config
	byState      [len(allStates)]atomic.Uint64
	notReady     atomic.Uint64
	canceled     atomic.Uint64
	samplerMu    sync.RWMutex
	rateSamplers map[float64]*RateSampler
}

// effectiveSampler 返回本次请求生效的盲测采样器：显式传入的 deps.Sampler 优先；
// 否则依据当前快照与可选策略组的生效采样率复用或构建并发安全的 RateSampler（0 表示关闭）。
func (r *Router) effectiveSampler(override Sampler, snap *snapshot.Snapshot, groupID *int64) Sampler {
	if override != nil {
		return override
	}
	if snap == nil {
		return nil
	}
	rate := snap.EffectiveBlindSampleRate(groupID)
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return nil
	}
	if rate > 1 {
		rate = 1
	}
	r.samplerMu.RLock()
	cur := r.rateSamplers[rate]
	r.samplerMu.RUnlock()
	if cur != nil {
		return cur
	}
	r.samplerMu.Lock()
	defer r.samplerMu.Unlock()
	if cur := r.rateSamplers[rate]; cur != nil {
		return cur
	}
	s, err := NewRateSampler(rate, nil)
	if err != nil {
		return nil
	}
	if r.rateSamplers == nil || len(r.rateSamplers) >= maxRateSamplers {
		r.rateSamplers = make(map[float64]*RateSampler)
	}
	r.rateSamplers[rate] = s
	return s
}

// New 校验配置并创建路由。
func New(cfg Config) (*Router, error) {
	if cfg.MinLevel == "" {
		cfg.MinLevel = fixture.LevelDocDerived
	}
	if !cfg.MinLevel.Valid() {
		return nil, fmt.Errorf("fixtures.min_level %q 非法：只能是 doc-derived 或 captured", cfg.MinLevel)
	}
	if cfg.DefaultPolicy == "" {
		cfg.DefaultPolicy = PolicyOpen
	}
	if !cfg.DefaultPolicy.Valid() {
		return nil, fmt.Errorf("全局降级策略 %q 非法：只能是 open 或 close", cfg.DefaultPolicy)
	}
	if cfg.ExtractMaxDepth < 0 {
		return nil, fmt.Errorf("抽取最大深度 %d 非法：不能为负数", cfg.ExtractMaxDepth)
	}
	if cfg.ExtractMaxBytes < 0 {
		return nil, fmt.Errorf("抽取最大字节数 %d 非法：不能为负数", cfg.ExtractMaxBytes)
	}
	return &Router{cfg: cfg}, nil
}

// Stats 返回当前计数。
func (r *Router) Stats() Stats {
	st := Stats{ByState: make(map[domain.RouteState]uint64, len(allStates)), NotReady: r.notReady.Load(), Canceled: r.canceled.Load()}
	for i, s := range allStates {
		st.ByState[s] = r.byState[i].Load()
	}
	return st
}

func (r *Router) count(s domain.RouteState) {
	for i, x := range allStates {
		if x == s {
			r.byState[i].Add(1)
			return
		}
	}
}

// Handle 处理一次请求并返回协议响应与路由结果。它不做 HTTP，也不执行注入/回填（交给 Customizer）。
//
// 流程：取快照（无则 503）→ 抽取文本并匹配规则 → Decide → 按决策：
//   - MISS_BYPASS：用问题档案声明的安全值生成协议安全响应，不调用上游；
//   - 其余：按决策注入（Customizer.Plan）→ 调用上游 → 成功则解析回填（Customizer.Resolve）；
//     上游失败（Error.Fallback 为真）按聚合策略降级；上游 4xx 原样回传；调用方取消不降级。
//
// 每个已就绪的请求恰好向 Recorder 发出一个审计事件，事件不含请求或上游响应的原文。
func (r *Router) Handle(ctx context.Context, req Request, deps Deps) Outcome {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	ad, parsed := req.Adapter, req.Parsed

	if deps.Observer != nil && parsed != nil && parsed.PassthroughReason != domain.ReasonUnparseable {
		deps.Observer.Observe(parsed)
	}

	var snap *snapshot.Snapshot
	if deps.Snapshots != nil {
		snap = deps.Snapshots.Load()
	}
	if snap == nil {
		r.notReady.Add(1)
		return Outcome{NotReady: true, Response: errorResponse(ad.ErrorResponse(adapter.ErrNotReady, ""))}
	}

	c := &call{r: r, deps: deps, req: req, snap: snap, safe: snap.SafeValues(), groupID: callerGroupID(req.CallerKey), now: now, start: start}
	ex := extract.Extract(parsed.Payload, extract.Options{
		MaxDepth: r.cfg.ExtractMaxDepth,
		MaxBytes: r.cfg.ExtractMaxBytes,
		SkipKeys: toSet(ad.SkipKeys()),
	})
	c.match = snap.Match(ex.Text)
	c.dec = Decide(Inputs{
		SnapshotReady:     true,
		Match:             c.match,
		ExtractTruncated:  ex.DepthTruncated || ex.ByteTruncated,
		Passthrough:       parsed.Passthrough,
		PassthroughReason: parsed.PassthroughReason,
		MinLevel:          r.cfg.MinLevel,
		Bypass:            func(min fixture.Level) adapter.Bypass { return ad.CanBypass(parsed, c.safe, min) },
		Sampler:           r.effectiveSampler(deps.Sampler, snap, c.groupID),
		AlwaysInject:      custom.HasAlwaysInjectCandidatesForGroup(parsed, snap, c.groupID),
	})
	c.decided = c.dec

	if c.dec.State == domain.RouteMissBypass {
		body, err := ad.SafeResponse(parsed, c.safe, r.cfg.MinLevel)
		if err == nil {
			out := c.outcome()
			out.Response = jsonResponse(http.StatusOK, body)
			return c.finish(out)
		}
		// 插件声称可短路却无法生成安全响应：不猜测安全值，退回转发（不注入）。
		c.dec.State, c.dec.Reason = domain.RouteMissForward, domain.ReasonSafeValueUndeclared
		c.dec.CallUpstream, c.dec.Inject = true, false
	}
	return c.callUpstream(ctx)
}

// call 是单次 Handle 的工作状态。
type call struct {
	r       *Router
	deps    Deps
	req     Request
	snap    *snapshot.Snapshot
	safe    snapshot.SafeValues
	groupID *int64
	now     func() time.Time
	start   time.Time

	match            snapshot.MatchResult
	decided          Decision // Decide 的原始结果
	dec              Decision // 经插件不一致修正后的决策
	plan             Plan
	called           bool
	status           int
	upstreamModel    string
	upstreamStart    time.Time
	upstreamEnd      time.Time
	upstreamReqBody  []byte
	upstreamRespBody []byte
	// sources 是本次实际上送请求中调用方原题的答案来源计数（ADR-0011），仅在调用上游时设置。
	sources answerSources
}

// answerSources 是调用方原题的答案来源计数：发往上游、被分类接管合成、按问题档案合成。
type answerSources struct {
	forwarded, replaced, synthesized int
}

func callerGroupID(id *domain.CallerKeyIdentity) *int64 {
	if id == nil {
		return nil
	}
	return id.PolicyGroupID
}

func (c *call) customizer() Customizer {
	if c.deps.Customizer != nil {
		return c.deps.Customizer
	}
	return NopCustomizer{}
}

func (c *call) planRequest() (Plan, error) {
	ad, parsed := c.req.Adapter, c.req.Parsed
	cust := c.customizer()
	if c.dec.InjectAlwaysOnly {
		if gc, ok := cust.(GroupCustomizer); ok {
			return gc.PlanAlwaysOnlyForGroup(ad, parsed, c.snap, c.groupID)
		}
		if ac, ok := cust.(AlwaysInjectCustomizer); ok {
			return ac.PlanAlwaysOnly(ad, parsed, c.snap)
		}
	}
	if gc, ok := cust.(GroupCustomizer); ok {
		return gc.PlanForGroup(ad, parsed, c.snap, c.groupID)
	}
	return cust.Plan(ad, parsed, c.snap)
}

func (c *call) callUpstream(ctx context.Context) Outcome {
	ad, parsed := c.req.Adapter, c.req.Parsed

	send := parsed
	if c.dec.Inject {
		plan, err := c.planRequest()
		if err != nil {
			return c.fallback("plan_error")
		}
		c.plan = plan
		if plan.Request != nil {
			send = plan.Request
		}
	}
	if c.deps.Upstream == nil {
		return c.fallback(string(upstream.KindNotConfigured))
	}

	c.called = true
	c.sources = answerSources{
		forwarded:   len(send.CallerQuestions()),
		replaced:    len(c.plan.Custom.ReplacedTargets),
		synthesized: len(c.plan.Custom.Synthesized),
	}
	if c.deps.TelemetryExporter != nil {
		c.upstreamReqBody = send.Raw
		c.upstreamStart = c.now()
	}
	resp, err := c.deps.Upstream.Do(ctx, ad.Protocol(), send.Raw, upstream.Meta{TraceID: parsed.TraceID, Header: c.req.Header})
	if c.deps.TelemetryExporter != nil {
		c.upstreamEnd = c.now()
		c.upstreamRespBody = resp.Body
	}
	c.status = resp.StatusCode
	if resp.Model != "" {
		c.upstreamModel = resp.Model
	}
	if err != nil {
		var ue *upstream.Error
		switch {
		case errors.As(err, &ue):
			switch {
			case ue.Kind == upstream.KindCanceled:
				return c.canceled()
			case !ue.Fallback():
				// 上游 4xx 是调用方错误：状态码、白名单头与体原样回传，不降级。
				status := resp.StatusCode
				if status == 0 {
					status = ue.StatusCode
				}
				c.status = status
				out := c.outcome()
				out.Response = Response{Status: status, Header: cloneHeader(resp.Header), Body: resp.Body}
				return c.finish(out)
			default:
				return c.fallback(string(ue.Kind))
			}
		case errors.Is(err, context.Canceled):
			return c.canceled()
		default:
			return c.fallback("unknown")
		}
	}

	body := resp.Body
	var results []audit.QuestionResult
	if c.dec.Inject {
		res, err := c.customizer().Resolve(ad, parsed, c.plan, resp.Body)
		if err != nil {
			return c.fallback("resolve_error")
		}
		body, results = res.Body, res.Results
	}
	out := c.outcome()
	out.Response = Response{Status: resp.StatusCode, Header: cloneHeader(resp.Header), Body: body}
	out.results = results
	return c.finish(out)
}

// fallback 按聚合策略降级（OD-06）：open 返回协议安全响应（针对调用方的原请求，不含注入题），
// 无法生成时与 close 一样返回协议风格的 5xx。
func (c *call) fallback(cause string) Outcome {
	ad, parsed := c.req.Adapter, c.req.Parsed
	var pol CategoryPolicies
	if c.deps.Policies != nil {
		pol = c.deps.Policies(c.snap)
	}
	policy := AggregatePolicy(pol, c.codes(), c.r.cfg.DefaultPolicy)

	resp := errorResponse(ad.ErrorResponse(adapter.ErrUpstreamFailure, ""))
	if policy == PolicyOpen {
		if body, err := ad.SafeResponse(parsed, c.safe, c.r.cfg.MinLevel); err == nil {
			resp = jsonResponse(http.StatusOK, body)
		}
	}
	out := c.outcome()
	out.State = domain.RouteUpstreamFallback
	out.Fallback, out.FallbackCause, out.FallbackPolicy = true, cause, policy
	out.Response = resp
	return c.finish(out)
}

func (c *call) canceled() Outcome {
	c.r.canceled.Add(1)
	out := c.outcome()
	out.Canceled = true
	return c.finish(out)
}

// codes 返回命中规则关联分类与实际注入分类的并集（按首次出现顺序去重）。
func (c *call) codes() []string {
	var out []string
	seen := map[string]struct{}{}
	for _, list := range [][]string{c.match.CategoryCodes, c.plan.Injected} {
		for _, code := range list {
			if _, dup := seen[code]; dup {
				continue
			}
			seen[code] = struct{}{}
			out = append(out, code)
		}
	}
	return out
}

func (c *call) outcome() Outcome {
	out := Outcome{
		Decision:            c.decided,
		State:               c.dec.State,
		Reason:              c.dec.Reason,
		MatchedRuleIDs:      append([]string(nil), c.match.RuleIDs...),
		MatchedRulePatterns: append([]string(nil), c.match.RulePatterns...),
		CategoryCodes:       c.codes(),
		UpstreamCalled:      c.called,
		UpstreamStatus:      c.status,
	}
	if len(out.MatchedRuleIDs) == 0 {
		out.MatchedRuleIDs = nil
		out.MatchedRulePatterns = nil
	}
	return out
}

// finish 补全原因码、计数，构造审计事件并发出。
func (c *call) finish(out Outcome) Outcome {
	if len(c.plan.Skipped) > 0 {
		// 被预算跳过的分类必须长期保留；事件只有一个原因码字段，该原因优先（OD-05）。
		out.Reason = domain.ReasonInjectionSkipped
	}
	end := c.now()
	ev := audit.Event{
		CreatedAt:           end,
		TraceID:             c.req.Parsed.TraceID,
		Protocol:            c.req.Parsed.Protocol,
		RouteState:          out.State,
		RouteReason:         out.Reason,
		MatchedRuleIDs:      nonNil(out.MatchedRuleIDs),
		MatchedRulePatterns: nonNil(out.MatchedRulePatterns),
		CategoryCodes:       nonNil(out.CategoryCodes),
		QuestionResults:     out.results,
		LatencyMS:           int(end.Sub(c.start).Milliseconds()),
		Fallback:            out.Fallback,
	}
	if c.req.CallerKey != nil && c.req.CallerKey.ID > 0 {
		keyID := c.req.CallerKey.ID
		ev.APIKeyID = &keyID
		ev.APIKeyName = c.req.CallerKey.Name
	}
	if ev.QuestionResults == nil {
		ev.QuestionResults = []audit.QuestionResult{}
	}
	if c.called {
		ev.CallerQuestionsForwarded = c.sources.forwarded
		ev.CallerQuestionsReplaced = c.sources.replaced
		ev.CallerQuestionsSynthesized = c.sources.synthesized
		model := c.req.Parsed.Model
		if c.upstreamModel != "" {
			model = c.upstreamModel
		}
		ev.UpstreamModel = safeModel(model)
	}
	ev.RetentionTier = audit.DeriveTier(ev)
	out.Event = &ev
	out.results = nil

	c.r.count(out.State)
	if c.deps.Recorder != nil {
		c.deps.Recorder.Emit(ev)
	}
	if c.deps.PayloadCapturer != nil && c.snap.CaptureTriggeredPayload() && hasTriggeredResult(ev.QuestionResults) {
		c.deps.PayloadCapturer.Capture(ev.TraceID, ev.Protocol, ev.CreatedAt, c.req.Parsed.Raw)
	}
	if c.deps.TelemetryExporter != nil {
		c.deps.TelemetryExporter.Emit(telemetry.Envelope{
			Event:                ev,
			CallStart:            c.start,
			CallEnd:              end,
			UpstreamCalled:       c.called,
			UpstreamStart:        c.upstreamStart,
			UpstreamEnd:          c.upstreamEnd,
			CallerRequestBody:    c.req.Parsed.Raw,
			CallerResponseBody:   out.Response.Body,
			UpstreamRequestBody:  c.upstreamReqBody,
			UpstreamResponseBody: c.upstreamRespBody,
		})
	}
	return out
}

func hasTriggeredResult(results []audit.QuestionResult) bool {
	for _, r := range results {
		if r.Triggered {
			return true
		}
	}
	return false
}

// modelPattern 限定写入审计事件的模型名：模型名来自调用方请求体，不是可信配置，
// 只接受短的标识符形状，其余一律丢弃，避免夹带原文（G4）。
var modelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

func safeModel(m string) string {
	if modelPattern.MatchString(m) {
		return m
	}
	return ""
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func toSet(keys []string) map[string]struct{} {
	m := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		m[k] = struct{}{}
	}
	return m
}

func jsonResponse(status int, body []byte) Response {
	return Response{Status: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: body}
}

func errorResponse(er adapter.ErrorResponse) Response {
	ct := er.ContentType
	if ct == "" {
		ct = "application/json"
	}
	return Response{Status: er.Status, Header: http.Header{"Content-Type": {ct}}, Body: er.Body}
}

func cloneHeader(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, v := range h {
		out[k] = append([]string(nil), v...)
	}
	return out
}
