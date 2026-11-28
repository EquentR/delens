package domain

// RouteState 是路由状态（五态，ADR-0007 第 1 条）。
type RouteState string

const (
	// RouteHitUpstream：规则命中，调用决策上游。
	RouteHitUpstream RouteState = "HIT_UPSTREAM"
	// RouteMissSampledUpstream：规则未命中但进入盲测采样，调用决策上游。
	RouteMissSampledUpstream RouteState = "MISS_SAMPLED_UPSTREAM"
	// RouteMissBypass：规则未命中、未采样且满足全部短路条件，生成协议安全响应。
	RouteMissBypass RouteState = "MISS_BYPASS"
	// RouteMissForward：规则未命中、未采样，但存在不可短路的原因而转发。
	RouteMissForward RouteState = "MISS_FORWARD"
	// RouteUpstreamFallback：决策上游失败，按分类策略降级。
	RouteUpstreamFallback RouteState = "UPSTREAM_FALLBACK"
)

// RouteReason 是路由原因码（ADR-0007 第 1 条）。零值表示没有原因。
type RouteReason string

const (
	ReasonUnknownQuestionType RouteReason = "UNKNOWN_QUESTION_TYPE"
	ReasonSafeValueUndeclared RouteReason = "SAFE_VALUE_UNDECLARED"
	ReasonExtractTruncated    RouteReason = "EXTRACT_TRUNCATED"
	ReasonUnsupportedFeature  RouteReason = "UNSUPPORTED_FEATURE"
	ReasonUnparseable         RouteReason = "UNPARSEABLE"
	ReasonInjectionSkipped    RouteReason = "INJECTION_SKIPPED"
)
