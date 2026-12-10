// Package gateway 实现 DeLens 网关 HTTP 层：按注册表挂载协议入口，完成请求解析、路由与响应装配。
//
// 单次请求流程（§2.5、§5.5）：
//  1. 按路径从注册表查找插件（404 若未找到）；
//  2. 拒绝非 POST 请求（协议风格 ErrMethodNotAllowed）；
//  3. 读取请求体，超过插件 Limits.MaxBodyBytes 时拒绝（ErrBodyTooLarge）；
//  4. 判断 Content-Type：非 application/json 时不调用 Parse，直接创建透传请求（UNSUPPORTED_FEATURE），
//     让上游返回原生错误（ADR-0007 第 6 条；交接文档 §3 波次 5 提示）；
//  5. application/json（含空值）：调用 ad.Parse，本地拒绝错误原样返回；
//  6. 委托 router.Router.Handle 完成抽取、匹配、决策、上游调用、降级与审计；
//  7. 写响应；调用方取消（Canceled）时不写响应。
//
// 注意：gateway 不检查快照就绪性——由 router 在 Handle 内部判断（无快照返回 503）。
package gateway

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/telemetry"
	"github.com/EquentR/delens/internal/trace"
)

// Deps 是网关处理器的依赖。
type Deps struct {
	// Registry 必须非 nil，包含已注册的协议插件。
	Registry *adapter.Registry
	// Snapshots 提供当前配置快照；*snapshot.Holder 满足该接口。
	Snapshots router.SnapshotSource
	// Upstream 是决策上游客户端；为 nil 时需要上游的请求按 not_configured 降级。
	Upstream router.Upstream
	// Sampler 是盲测采样器；nil 表示不采样。
	Sampler router.Sampler
	// Recorder 接收审计事件；nil 时丢弃。
	Recorder audit.Recorder
	// Observer 异步去重采集调用方目标题结构元数据；nil 时不采集。
	Observer router.QuestionObserver
	// PayloadCapturer 在全局开关开启且分类触发阈值时异步留存完整请求体；nil 时不留存。
	PayloadCapturer router.PayloadCapturer
	// TelemetryExporter 异步将审计事件及可选载荷外发至 OTLP 或 Langfuse；nil 时不外发。
	TelemetryExporter telemetry.Exporter
	// Customizer 负责注入与回填；nil 时使用 customizerAdapter（封装 custom.PlanRequest/Resolve）。
	Customizer router.Customizer
	// Policies 提供分类降级策略；nil 时取全局默认。
	Policies router.PolicySource
	// MaxBodyBytes 是全局请求体大小上限（可选）；大于 0 时与插件 Limits.MaxBodyBytes 取较小值。
	MaxBodyBytes int64
	// RouterCfg 是路由配置；零值使用默认（doc-derived / open）。
	RouterCfg router.Config
	// Logger 供调试日志；nil 时不输出。
	Logger *zap.Logger
}

// Handler 是网关 HTTP 处理器，并发安全（创建后只读）。
type Handler struct {
	deps   Deps
	rt     *router.Router
	cust   router.Customizer
	logger *zap.Logger
}

// New 校验配置并创建网关处理器。
func New(deps Deps) (http.Handler, error) {
	rt, err := router.New(deps.RouterCfg)
	if err != nil {
		return nil, err
	}
	cust := deps.Customizer
	if cust == nil {
		cust = customizerAdapter{}
	}
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Handler{deps: deps, rt: rt, cust: cust, logger: logger}, nil
}

// ServeHTTP 处理单次 HTTP 请求。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. 按路径查找插件
	ad, ok := h.deps.Registry.ByPath(r.URL.Path)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"路径不存在"}}`))
		return
	}

	// 2. 仅接受 POST
	if r.Method != http.MethodPost {
		er := ad.ErrorResponse(adapter.ErrMethodNotAllowed, "")
		writeErrorResponse(w, er)
		return
	}

	// 3. 读取请求体（带大小限制：协议上限与全局配置上限取较小值）
	limits := ad.Limits()
	maxBody := int64(limits.MaxBodyBytes)
	if h.deps.MaxBodyBytes > 0 && (maxBody <= 0 || h.deps.MaxBodyBytes < maxBody) {
		maxBody = h.deps.MaxBodyBytes
	}
	body, tooLarge, err := readBodyWithLimit(r, maxBody)
	if err != nil {
		h.logger.Warn("读取请求体失败",
			zap.String("trace_id", trace.FromContext(r.Context())),
			zap.String("path", r.URL.Path),
		)
		er := ad.ErrorResponse(adapter.ErrInternal, "读取请求体失败")
		writeErrorResponse(w, er)
		return
	}
	if tooLarge {
		er := ad.ErrorResponse(adapter.ErrBodyTooLarge, "")
		writeErrorResponse(w, er)
		return
	}

	// 4. 获取 trace id（server 中间件已注入上下文；无中间件时回落到 HTTP 头，非法则生成新 id）。
	// 注意：当 gateway 经 server.New 挂载时，server 的 traceMiddleware 已保证上下文中有合法的 trace id；
	// 但 gateway 也可单独作为 http.Handler 使用（如集成测试），此时需自行从头读取或生成。
	traceID := trace.FromContext(r.Context())
	if !trace.Valid(traceID) {
		traceID = r.Header.Get(trace.HeaderName)
		if !trace.Valid(traceID) {
			traceID = trace.New()
		}
	}

	// 5. 判断 Content-Type：非 application/json 时透传（multipart 等），不调用 Parse。
	//    网关需按 Content-Type 兜底透传：即非 application/json 的请求原样转发上游（ADR-0007 第 6 条）。
	var parsed *domain.ParsedRequest
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		parsed = &domain.ParsedRequest{
			Protocol:          ad.Protocol(),
			TraceID:           traceID,
			Raw:               body,
			Passthrough:       true,
			PassthroughReason: domain.ReasonUnsupportedFeature,
		}
	} else {
		parsed, err = ad.Parse(body, traceID)
		if err != nil {
			var re *adapter.RejectError
			if errors.As(err, &re) {
				er := ad.ErrorResponse(re.Kind, re.Detail)
				writeErrorResponse(w, er)
				return
			}
			er := ad.ErrorResponse(adapter.ErrInternal, "")
			writeErrorResponse(w, er)
			return
		}
	}

	// 6. 委托路由处理
	req := router.Request{
		Adapter: ad,
		Parsed:  parsed,
		Header:  r.Header,
	}
	if id, ok := callerkey.FromContext(r.Context()); ok {
		idCopy := id
		req.CallerKey = &idCopy
	}
	routerDeps := router.Deps{
		Snapshots:         h.deps.Snapshots,
		Upstream:          h.deps.Upstream,
		Sampler:           h.deps.Sampler,
		Recorder:          h.deps.Recorder,
		Observer:          h.deps.Observer,
		PayloadCapturer:   h.deps.PayloadCapturer,
		TelemetryExporter: h.deps.TelemetryExporter,
		Customizer:        h.cust,
		Policies:          h.deps.Policies,
	}
	outcome := h.rt.Handle(r.Context(), req, routerDeps)

	// 7. 写响应
	if outcome.Canceled {
		// 调用方已取消，不写响应
		return
	}
	resp := outcome.Response
	writeResponse(w, resp)
}

// isJSONContentType 判断 Content-Type 是否为 application/json（含参数，如 charset=utf-8）。
// 空值视为 JSON（允许省略 Content-Type）。
func isJSONContentType(ct string) bool {
	if ct == "" {
		return true
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	// 去掉参数（如 "; charset=utf-8"）
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct == "application/json"
}

// readBodyWithLimit 读取请求体，限制在 maxBytes 以内。
// 返回 (body, tooLarge, err)：tooLarge=true 时 body 无效，err 为读取本身的错误。
func readBodyWithLimit(r *http.Request, maxBytes int64) ([]byte, bool, error) {
	lr := io.LimitReader(r.Body, maxBytes+1)
	body, err := io.ReadAll(lr)
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > maxBytes {
		return nil, true, nil
	}
	return body, false, nil
}

// writeErrorResponse 写出协议风格的错误响应。
func writeErrorResponse(w http.ResponseWriter, er adapter.ErrorResponse) {
	ct := er.ContentType
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(er.Status)
	_, _ = w.Write(er.Body)
}

// writeResponse 写出路由结果响应（Status=0 时不写）。
func writeResponse(w http.ResponseWriter, resp router.Response) {
	if resp.Status == 0 {
		return
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write(resp.Body)
}
