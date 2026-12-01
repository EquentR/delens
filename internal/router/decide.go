package router

import (
	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/snapshot"
)

// Inputs 是 Decide 的全部输入。Decide 不读取任何全局状态；唯一的副作用是消耗 Sampler
// 的随机数（Sampler 由调用方注入，测试中可替换为确定性实现）。
type Inputs struct {
	// SnapshotReady 报告是否已有可用快照。为 false 时 Decide 返回“未就绪”决策，
	// 网关据此返回 503 而不是放行（TASK-10 / TASK-18）。
	SnapshotReady bool
	// Match 是规则匹配结果。
	Match snapshot.MatchResult
	// ExtractTruncated 表示载荷抽取因深度或字节上限被截断（extract.Result 的两个截断标志之一）。
	ExtractTruncated bool
	// Passthrough 与 PassthroughReason 取自 domain.ParsedRequest：插件认为请求必须原样转发
	// （不支持特性、无法解析、未知问题类型等）。透传请求即使规则命中也不注入。
	Passthrough       bool
	PassthroughReason domain.RouteReason
	// MinLevel 是 fixtures.min_level（OD-10）。缺失或非法时一律不短路。
	MinLevel fixture.Level
	// Bypass 是插件的短路判定（通常是对 adapter.CanBypass 的封装）。仅在需要时才会被调用
	// （规则命中、采样命中、透传、抽取截断时都不会调用），nil 表示不可短路。
	Bypass func(min fixture.Level) adapter.Bypass
	// Sampler 是盲测采样器，nil 表示不采样。仅在规则未命中且请求未被透传时才会被调用。
	Sampler Sampler
	// AlwaysInject 表示当前非透传请求存在至少一条适用的 always_inject 分类。
	// 为真时，未命中规则且未采样的请求不得短路，改为 MISS_FORWARD 并仅注入 always_inject 分类。
	AlwaysInject bool
}

// Decision 是路由决策。
type Decision struct {
	// Ready 为 false 表示没有可用快照：其余字段无意义，调用方应返回 503（ErrNotReady）。
	Ready bool
	// State 是五态路由状态之一（Decide 不会产生 UPSTREAM_FALLBACK，它由上游失败后的编排层产生）。
	State domain.RouteState
	// Reason 是路由原因码。MISS_FORWARD 恒有原因码；HIT_UPSTREAM、MISS_SAMPLED_UPSTREAM 在请求
	// 被透传或抽取被截断时附带（ADR-0007 第 1 条）；MISS_BYPASS 没有原因码。
	Reason domain.RouteReason
	// Sampled 表示采样器在本次决策中抽中了该请求。
	Sampled bool
	// Inject 表示是否向上游请求注入自定义分类问题：HIT_UPSTREAM、MISS_SAMPLED_UPSTREAM
	// 以及存在适用 always_inject 分类的 MISS_FORWARD 且请求未被透传时为真。
	Inject bool
	// InjectAlwaysOnly 为 true 时表示仅注入开启 always_inject 的分类（用于 MISS_FORWARD）；
	// 为 false 且 Inject 为 true 时注入全部已启用且开启 inject 的分类。
	InjectAlwaysOnly bool
	// CallUpstream 表示是否调用决策上游：除 MISS_BYPASS 以外都为真。
	CallUpstream bool
}

// Decide 是路由决策纯函数，规则按优先级依次为（规格 §2.5、§4.2，ADR-0007）：
//
//  1. 无快照 → 未就绪决策。
//  2. 规则命中 → HIT_UPSTREAM（优先于一切，包括采样）。请求被透传时调用上游但不注入，
//     原因码取透传原因，其次取抽取截断。
//  3. 未命中且请求被透传 → MISS_FORWARD，原因码为透传原因。透传请求无法注入，采样没有意义，
//     因此不消耗采样器，也不统计为盲测采样。
//  4. 未命中且采样命中 → MISS_SAMPLED_UPSTREAM（注入）；抽取截断时附带原因码。
//  5. 未命中、未采样：抽取截断 → MISS_FORWARD（EXTRACT_TRUNCATED，截断的请求不得短路）；
//     否则以插件的短路判定为准：可短路 → MISS_BYPASS，不可短路 → MISS_FORWARD 并带插件给出的原因码。
//
// 关键约束（G1）：MISS_BYPASS 只在“插件确认全部问题类型有已验证且不低于 min_level 的 fixture、
// 每题有已声明安全值，且抽取未截断、请求未透传”时产生；任何缺失的信息都按不可短路处理。
func Decide(in Inputs) Decision {
	if !in.SnapshotReady {
		return Decision{}
	}
	d := Decision{Ready: true}

	passReason := in.PassthroughReason
	if in.Passthrough && passReason == "" {
		passReason = domain.ReasonUnparseable // 适配器未给原因时保守记录
	}
	// attached 是“命中/采样”状态附带的原因码：透传优先于截断。
	attached := domain.RouteReason("")
	switch {
	case in.Passthrough:
		attached = passReason
	case in.ExtractTruncated:
		attached = domain.ReasonExtractTruncated
	}

	if in.Match.Hit {
		d.State, d.Reason = domain.RouteHitUpstream, attached
		d.Inject, d.CallUpstream = !in.Passthrough, true
		return d
	}

	if in.Passthrough {
		d.State, d.Reason = domain.RouteMissForward, passReason
		d.CallUpstream = true
		return d
	}

	if in.Sampler != nil && in.Sampler.Sample() {
		d.State, d.Reason, d.Sampled = domain.RouteMissSampledUpstream, attached, true
		d.Inject, d.CallUpstream = true, true
		return d
	}

	d.CallUpstream = true
	if in.AlwaysInject {
		d.Inject = true
		d.InjectAlwaysOnly = true
	}
	if in.ExtractTruncated {
		d.State, d.Reason = domain.RouteMissForward, domain.ReasonExtractTruncated
		return d
	}
	// Bypass==nil 表示没有短路判定函数（如装配层未注入），等同于无法确认安全值。
	if in.Bypass == nil {
		d.State, d.Reason = domain.RouteMissForward, domain.ReasonSafeValueUndeclared
		return d
	}
	// MinLevel 非法时无法进行等级比较，保守转发（防止配置错误绕过等级门槛）。
	if !in.MinLevel.Valid() {
		d.State, d.Reason = domain.RouteMissForward, domain.ReasonInvalidMinLevel
		return d
	}
	b := in.Bypass(in.MinLevel)
	if !b.OK {
		d.State, d.Reason = domain.RouteMissForward, forwardReason(b.Reason)
		return d
	}
	if in.AlwaysInject {
		d.State, d.Reason = domain.RouteMissForward, domain.ReasonAlwaysInject
		return d
	}
	d.State, d.Reason, d.CallUpstream = domain.RouteMissBypass, "", false
	return d
}

// forwardReason 规整插件给出的不可短路原因码；空值或不属于“不可短路”集合的值按
// UNKNOWN_QUESTION_TYPE 处理，保证 MISS_FORWARD 恒有可解释的原因码。
// INVALID_MIN_LEVEL 由路由自身判断（MinLevel 非法时），不经此函数流转。
func forwardReason(r domain.RouteReason) domain.RouteReason {
	switch r {
	case domain.ReasonUnknownQuestionType, domain.ReasonSafeValueUndeclared,
		domain.ReasonExtractTruncated, domain.ReasonUnsupportedFeature, domain.ReasonUnparseable:
		return r
	}
	return domain.ReasonUnknownQuestionType
}
