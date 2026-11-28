// Package domain 定义核心与协议插件之间共享的纯类型：协议、问题、标准载荷、
// 通用风险标准层结果、路由状态与原因码。
//
// 本包无任何外部依赖，且只含数据与极少数命名空间辅助函数，不含校验逻辑
// （校验属于 risk 与各协议插件）。字段与研究文档
// docs/research/universal-risk-standard-layer-analysis.md §4.2 对应。
package domain

import "strings"

// Protocol 是协议标识，同时用作 fixture 的 protocol 字段。
type Protocol string

const (
	ProtocolSystemOne Protocol = "systemone"
	ProtocolDecisions Protocol = "decisions"
)

// QuestionKind 是协议无关的标准问题类型。
type QuestionKind string

const (
	KindBinary      QuestionKind = "binary"
	KindCategorical QuestionKind = "categorical"
	KindOrdinal     QuestionKind = "ordinal"
)

// InjectedPrefix 是注入题的题号/name 前缀（ADR-0007 第 3 条）。
const InjectedPrefix = "__delens_"

// InjectedID 返回分类 code 对应的注入题题号/name。
func InjectedID(code string) string { return InjectedPrefix + code }

// IsInjectedID 判断题号/name 是否位于注入命名空间。
func IsInjectedID(id string) bool { return strings.HasPrefix(id, InjectedPrefix) }

// InjectedCode 从注入题号中还原分类 code；不是注入题号时 ok 为 false。
func InjectedCode(id string) (code string, ok bool) {
	if !IsInjectedID(id) {
		return "", false
	}
	return strings.TrimPrefix(id, InjectedPrefix), true
}

// Question 是请求中的一个问题。
type Question struct {
	// ID 是题号（System One）或 name（Decisions）。Decisions 的 name 可缺省，此时为空，
	// 题序下标 Index 才是稳定的定位方式。
	ID string
	// Index 是该问题在请求问题列表中的位置（从 0 开始）。
	Index int
	// SourceType 是协议原生的问题类型，如 noul、predicate、choice、score。
	SourceType string
	// Kind 是标准问题类型；协议插件不认识该问题类型时为空。
	Kind QuestionKind
	// Injected 表示这是 DeLens 注入的问题。
	Injected bool
}

// ParsedRequest 是协议插件解析后的请求。
type ParsedRequest struct {
	TraceID  string
	Protocol Protocol
	Model    string
	// Payload 是待抽取文本的已解码 JSON 树（System One 的 state、Decisions 的 input）。
	Payload any
	// Questions 是请求中的全部问题，按请求顺序；注入后包含追加的注入题。
	Questions []Question
	// Raw 是原始请求体，仅用于透传与改写，不得写入日志或审计。
	Raw []byte
	// Passthrough 表示请求必须原样转发：不注入、不短路。
	Passthrough bool
	// PassthroughReason 是透传的原因码，仅在 Passthrough 为 true 时有意义。
	PassthroughReason RouteReason
}

// CallerQuestions 返回非注入题（保持请求顺序）。
func (r *ParsedRequest) CallerQuestions() []Question {
	out := make([]Question, 0, len(r.Questions))
	for _, q := range r.Questions {
		if !q.Injected {
			out = append(out, q)
		}
	}
	return out
}

// QuestionSpec 是协议无关的问题定义，由插件渲染为具体协议的问题（ADR-0005 附录 A.2）。
type QuestionSpec struct {
	// Code 是自定义分类 code，注入题号为 InjectedID(Code)。
	Code string
	Kind QuestionKind
	// Instructions 是判定标准（binary、categorical、ordinal 均可使用）。
	Instructions string
	// Options 是 categorical 的有序选项。
	Options []OptionSpec
	// Levels 是 ordinal 的有序等级，从低到高。
	Levels []LevelSpec
}

// OptionSpec 是 categorical 的一个选项。Value 为 string 或 bool。
type OptionSpec struct {
	Value       any
	Description string
}

// LevelSpec 是 ordinal 的一个等级。
type LevelSpec struct {
	Label       string
	Description string
}

// StandardValue 是以标准层表示的一个取值，用于问题档案的安全值与回填模板。
// 按 Kind 只使用对应字段：binary 用 Probability，categorical 用 Selected，ordinal 用 Level。
type StandardValue struct {
	Kind        QuestionKind
	Probability float64
	// Selected 是 categorical 选中的值，string 或 bool。
	Selected any
	// Level 是 ordinal 选中的等级索引（从 0 开始）。
	Level int
}

// BinaryResult 是 binary 标准层结果。
type BinaryResult struct {
	Probability float64
	// Confidence 可空：System One 的 noul 没有置信度；Decisions 协议的 predicate 是否有仍待核实（I-02）。
	Confidence *float64
	// SourceType 是源类型（noul 或 predicate）。
	SourceType string
}

// SourceChoice 记录 categorical 的一个源选项，用于逆向映射。
type SourceChoice struct {
	// Value 是原始类型的选项值，string 或 bool。
	Value any
	// OriginalIndex 是数组式协议中的顺序；对象式协议（无序）为 nil。
	OriginalIndex *int
}

// CategoricalResult 是 categorical 标准层结果。
type CategoricalResult struct {
	// SelectedValue 保留原始类型，string 或 bool。
	SelectedValue any
	// Probabilities 的键是选项值序列化后的字符串。
	Probabilities map[string]float64
	Confidence    *float64
	SourceChoices []SourceChoice
}

// ScoreSemantics 标记 ordinal 选中值的语义。
type ScoreSemantics string

const (
	// ScoreExpectedValue 是分布的加权期望（System One）。
	ScoreExpectedValue ScoreSemantics = "expected_value"
	// ScoreMostLikely 是概率最高的等级（Decisions）。
	ScoreMostLikely ScoreSemantics = "most_likely"
)

// OrdinalResult 是 ordinal 标准层结果。
type OrdinalResult struct {
	SelectedScore float64
	// Probabilities 与 LevelLabels 的键均为等级索引的字符串（"0"、"1"……）。
	Probabilities        map[string]float64
	LevelLabels          map[string]string
	Confidence           *float64
	LevelCount           int
	SourceScoreSemantics ScoreSemantics
}

// Refusal 表示协议允许的单题拒绝（Decisions 的 type: "refusal"）。
type Refusal struct {
	Reason string
}

// ResultMetadata 是审计与追溯用的来源信息，不含原文。
type ResultMetadata struct {
	SourceProtocol   Protocol
	SourceQuestionID string
}

// StandardResult 是单题的通用风险标准层结果。仅数据，不含校验。
// 恰有一个 binary / categorical / ordinal / refusal 非空，与 Kind 对应（refusal 时 Kind 可为空）。
type StandardResult struct {
	SourceQuestionType string
	Kind               QuestionKind
	Binary             *BinaryResult
	Categorical        *CategoricalResult
	Ordinal            *OrdinalResult
	Refusal            *Refusal
	Metadata           ResultMetadata
}
