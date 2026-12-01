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
	// ReasonUnknownQuestionType：含无已验证 fixture 的问题类型。
	ReasonUnknownQuestionType RouteReason = "UNKNOWN_QUESTION_TYPE"
	// ReasonSafeValueUndeclared：类型有 fixture，但问题没有已声明安全值的档案。
	ReasonSafeValueUndeclared RouteReason = "SAFE_VALUE_UNDECLARED"
	// ReasonExtractTruncated：载荷抽取因深度或字节上限被截断。
	ReasonExtractTruncated RouteReason = "EXTRACT_TRUNCATED"
	// ReasonUnsupportedFeature：图片、box、multipart、流式、保留前缀等不支持特性。
	ReasonUnsupportedFeature RouteReason = "UNSUPPORTED_FEATURE"
	// ReasonUnparseable：请求无法被插件解析，但仍可原样转发。
	ReasonUnparseable RouteReason = "UNPARSEABLE"
	// ReasonInjectionSkipped：某些启用分类因题数预算未能注入。
	ReasonInjectionSkipped RouteReason = "INJECTION_SKIPPED"
	// ReasonInvalidMinLevel：fixtures.min_level 配置值非法，无法进行短路等级比较，
	// 保守转发以避免绕过等级门槛（配置错误，不同于请求层面的问题类型缺口）。
	ReasonInvalidMinLevel RouteReason = "INVALID_MIN_LEVEL"
	// ReasonAlwaysInject：规则未命中且未采样，原本可短路，但存在适用的 always_inject 分类而转发上游注入。
	ReasonAlwaysInject RouteReason = "ALWAYS_INJECT"
)
