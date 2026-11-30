// Package adapter 定义协议插件接口与插件注册表。
//
// 接口是核心与协议之间的唯一接缝（ADR-0004 附录 A）：核心只理解 domain 中的
// 标准类型；任何协议细节（字段名、答案形状、错误体）都留在插件内。
// 本包只依赖 domain 与 fixture，不得 import 任何具体插件。
package adapter

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// Limits 是协议的体积与题数上限。
type Limits struct {
	// MaxBodyBytes 是请求体上限，超过时 Parse 返回 ErrBodyTooLarge。
	MaxBodyBytes int
	// MaxQuestions 是单请求总题数上限（含注入题）：System One 为 16，Decisions 为 400。
	MaxQuestions int
}

// Answer 是一个不透明的协议答案。核心不理解 Raw 的内部结构，只有插件理解。
type Answer struct {
	// Index 是对应问题在请求问题列表中的下标。
	Index int
	// QuestionID 是对应问题的题号/name（Decisions 可缺省为空）。
	QuestionID string
	// Raw 是该协议答案的 JSON。
	Raw json.RawMessage
}

// UpstreamAnswers 是解析后的上游响应：调用方答案与注入答案分离。
type UpstreamAnswers struct {
	// Caller 是调用方问题的答案，按请求原序。
	Caller []Answer
	// Injected 是注入题的答案，键为注入题的题号（__delens_<code>）。
	Injected map[string]Answer
}

// SafeValues 由消费方（路由/网关）实现，向插件提供"已声明的安全值"。
// 档案配置在 risk 中，插件不得依赖 risk，因此通过该小接口读取（ADR-0007 第 2 条）。
type SafeValues interface {
	// SafeValue 返回问题 q 在协议 p 下已声明的安全值；没有档案时 ok 为 false。
	SafeValue(p domain.Protocol, q domain.Question) (v domain.StandardValue, ok bool)
}

// Bypass 是短路判定结果。
type Bypass struct {
	// OK 为 true 当且仅当每个问题都满足 ADR-0007 第 2 条的三个条件。
	OK bool
	// Reason 在 OK 为 false 时给出原因码。
	Reason domain.RouteReason
	// QuestionIndex 在 OK 为 false 且由某个问题引起时给出该问题的下标，否则为 -1。
	QuestionIndex int
}

// ErrorKind 是插件可生成的本地错误种类。
type ErrorKind string

const (
	ErrBodyTooLarge         ErrorKind = "body_too_large"
	ErrInvalidJSON          ErrorKind = "invalid_json"
	ErrInvalidTraceID       ErrorKind = "invalid_trace_id"
	ErrMethodNotAllowed     ErrorKind = "method_not_allowed"
	ErrUnsupportedMediaType ErrorKind = "unsupported_media_type"
	// ErrNotReady 表示 DeLens 尚未就绪（例如没有可用快照），对应 503。
	ErrNotReady ErrorKind = "not_ready"
	// ErrUpstreamFailure 表示决策上游失败且按 Fail-Close 处理，对应 5xx。
	ErrUpstreamFailure ErrorKind = "upstream_failure"
	ErrInternal        ErrorKind = "internal"
)

// AllErrorKinds 列出全部本地错误种类，供一致性测试遍历。
func AllErrorKinds() []ErrorKind {
	return []ErrorKind{
		ErrBodyTooLarge, ErrInvalidJSON, ErrInvalidTraceID, ErrMethodNotAllowed,
		ErrUnsupportedMediaType, ErrNotReady, ErrUpstreamFailure, ErrInternal,
	}
}

// ErrorResponse 是协议风格的本地错误响应。
// 两个协议的错误体格式仍属待研究（规格 §9），不对字节级兼容作承诺。
type ErrorResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

// RejectError 表示请求在本地被拒绝（仅限无法转发的情形，ADR-0007 第 6 条）。
type RejectError struct {
	Kind ErrorKind
	// Detail 是面向运维的说明，不得包含请求原文。
	Detail string
}

func (e *RejectError) Error() string {
	if e.Detail == "" {
		return "请求被拒绝：" + string(e.Kind)
	}
	return fmt.Sprintf("请求被拒绝（%s）：%s", e.Kind, e.Detail)
}

// 哨兵错误。
var (
	// ErrMalformedAnswer 表示答案无法映射到标准层（缺失、格式不符、概率超出容差）。
	// 调用方应把它当作该分类的上游失败，按分类的降级策略处理（ADR-0007 第 4 条）。
	ErrMalformedAnswer = errors.New("答案格式异常")
	// ErrCannotBypass 表示在不满足短路条件时请求了安全响应。
	ErrCannotBypass = errors.New("不满足短路条件，不能生成安全响应")
	// ErrPassthrough 表示对透传请求执行了注入。
	ErrPassthrough = errors.New("请求被标记为透传，不能注入")
	// ErrBudgetExceeded 表示注入后的总题数超过协议上限。
	ErrBudgetExceeded = errors.New("注入后总题数超过协议上限")
)

// MalformedAnswerError 构造包装 ErrMalformedAnswer 的错误。消息只含结构性说明与数量，
// 不含选项名、等级描述等来自调用方请求的内容（敏感原文不写入日志，AGENTS.md）。
// 两个协议插件共用此函数，避免各自定义包级同名函数导致语义分叉（ADR-0005 B.3）。
func MalformedAnswerError(format string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrMalformedAnswer, fmt.Sprintf(format, args...))
}

// MalformedDistributionError 把分布校验错误同时标记为 ErrMalformedAnswer 与
// 原始分布错误（通常还满足 errors.Is(err, domain.ErrMalformedDistribution)）。
// 两个协议插件共用此函数，避免语义分叉（ADR-0005 B.3）。
func MalformedDistributionError(err error) error {
	return fmt.Errorf("%w：%w", ErrMalformedAnswer, err)
}

// ProtocolAdapter 是协议插件接口。实现必须并发安全。
type ProtocolAdapter interface {
	// Protocol 返回协议标识。
	Protocol() domain.Protocol
	// Path 返回入口路径，如 "/v1/systemone"。
	Path() string
	// Limits 返回体积与题数上限。
	Limits() Limits
	// SkipKeys 返回载荷抽取需要跳过的协议元数据键。
	SkipKeys() []string

	// Parse 解析请求。trace id 非法返回 *RejectError（ErrInvalidTraceID）；
	// 体积超限、非 JSON 返回 *RejectError；不支持的特性与未知问题类型不是错误，
	// 返回 Passthrough 为 true 并带原因码的请求。
	Parse(body []byte, traceID string) (*domain.ParsedRequest, error)

	// Coverage 基于已注册的 fixture 回答某源问题类型是否被覆盖。
	Coverage(sourceType string, min fixture.Level) fixture.Coverage
	// CanBypass 判断是否可以对整个请求短路。每个问题须同时满足：请求与响应 fixture 已验证
	// 且不低于 min、存在已验证的 safe_response fixture、有已声明的安全值。
	CanBypass(req *domain.ParsedRequest, safe SafeValues, min fixture.Level) Bypass
	// SafeResponse 生成协议安全响应（usage 为零值）。CanBypass 为否时返回 ErrCannotBypass。
	SafeResponse(req *domain.ParsedRequest, safe SafeValues, min fixture.Level) ([]byte, error)

	// Inject 把 specs 渲染为协议问题并按顺序追加到题序末尾，返回改写后的请求：Raw 为新请求体，
	// Questions 在原问题之后追加 Injected 为 true 的注入题，其余字段不变。不改动入参。
	// 透传请求返回 ErrPassthrough；总题数超过 Limits().MaxQuestions 返回 ErrBudgetExceeded。
	// （注入后的请求体不能再经 Parse 区分注入题与调用方题，所以由 Inject 直接给出解析结果。）
	Inject(req *domain.ParsedRequest, specs []domain.QuestionSpec) (*domain.ParsedRequest, error)
	// Rewrite 构造替换模式的上游请求：跳过 excludeCallerIndices 指定的调用方原题下标，
	// 保留其余调用方原题，并把 specs 渲染为注入题追加在末尾。不改动入参。
	// 透传请求返回 ErrPassthrough；重写后总题数超过 Limits().MaxQuestions 返回 ErrBudgetExceeded；
	// 下标越界或重写后没有任何问题返回错误。excludeCallerIndices 为空时行为等价于 Inject。
	Rewrite(req *domain.ParsedRequest, specs []domain.QuestionSpec, excludeCallerIndices []int) (*domain.ParsedRequest, error)
	// ParseUpstream 解析上游响应，分离调用方答案与注入答案。req 为发给上游的请求
	// （含注入题），缺失或不匹配的答案由调用方按分类策略处理。
	ParseUpstream(req *domain.ParsedRequest, body []byte) (*UpstreamAnswers, error)
	// ToStandard 把问题 q 的答案映射为标准层结果；格式异常返回 ErrMalformedAnswer。
	// req 提供问题定义（选项、等级数）。
	ToStandard(req *domain.ParsedRequest, q domain.Question, a Answer) (domain.StandardResult, error)
	// Render 把标准值渲染为问题 q 的协议答案（安全值、高风险值模板）。
	// req 提供问题定义；值与问题定义不符（如选中值不在选项内）返回错误。
	Render(req *domain.ParsedRequest, q domain.Question, v domain.StandardValue) (Answer, error)
	// Assemble 组装返回给调用方的响应：剥离全部注入题答案，调用方答案的数量、顺序与键
	// 不变；overrides 的键是题序下标，只能覆盖调用方问题，覆盖注入题或不存在的下标返回错误。
	Assemble(req *domain.ParsedRequest, upstreamBody []byte, overrides map[int]Answer) ([]byte, error)
	// AssembleReplaced 按调用方原请求 original 的题序组装最终响应：upstream 为实际发往上游的请求
	// （移除了 excludedCallerIndices 指定的调用方原题并追加了注入题），overrides 的键为 original
	// 的题序下标（被移除的调用方原题必须出现在 overrides 中）；注入题答案全部剥离，顶层字段原样保留。
	AssembleReplaced(original, upstream *domain.ParsedRequest, excludedCallerIndices []int, upstreamBody []byte, overrides map[int]Answer) ([]byte, error)

	// ErrorResponse 生成协议风格的本地错误响应，对同一输入输出稳定。
	ErrorResponse(kind ErrorKind, detail string) ErrorResponse
}
