// Package decisions 是 Decisions 协议（POST /v1/decisions）的协议插件。
//
// 请求为 model + input + questions（有序数组，1–400 题）；响应为 model + answers（按题序）
// + usage。本插件覆盖 predicate、choice、score 三种已核实的问题类型；图片、文件、流式、
// 未知字段与未核实的结构一律标记透传，不注入、不短路（ADR-0007 第 6 条）。
//
// 已知信息缺口（见 docs/plans/phase-1-implementation.md §5.7）：
//   - I-01：没有真实抓包，全部 fixture 为 doc-derived（源自官方文档的示例与 schema）；
//     错误体形状未在官方文档中完整给出，保持 pending，本地错误体仅采用常见的
//     {"error": {...}} 形状，不承诺字节级兼容。
//   - I-02：研究文档对 predicate 是否含 confidence 前后矛盾。已对照官方 Returns schema 与示例
//     核实：predicate 答案只有 type、name、probability，没有 confidence。因此标准层
//     binary.confidence 对 predicate 保持 nil。
//   - I-03：input 结构化输入的元数据键未穷举。本插件按官方文档列出的输入项字段声明
//     SkipKeys（role、type、phase、status、detail、mode、id、call_id、namespace）；文档
//     新增字段时需复核，未列入的键会被抽取（偏保守，只可能多扫描）。
//   - I-09：各部署对 /v1/decisions 的支持需按版本核查；本插件不含任何部署专用逻辑。
//
// 标准层映射（入映射 ToStandard、出映射 FromStandard）见 mapper.go，规则与已知有损点见 ADR-0005
// 附录 B 与 internal/adapters 的跨协议往返测试。
package decisions

import (
	"fmt"
	"sort"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

const (
	// MaxBodyBytes 是请求体的本地缓冲上限（16 MiB）。这是 DeLens 的内存保护值，
	// 不是协议规定值：官方文档允许单个文本最长 10 MiB，更大的请求由本地拒绝。
	MaxBodyBytes = 16 << 20
	// MaxQuestions 是单请求总题数上限（含注入题），与官方文档的 1–400 一致。
	MaxQuestions = 400

	// 协议问题类型。
	typePredicate = "predicate"
	typeChoice    = "choice"
	typeScore     = "score"
	// typeRefusal 是任何问题都可能返回的单题拒绝，不是请求中的问题类型。
	typeRefusal = "refusal"

	// 官方文档的取值范围：choice 2–255 项，score 2–10 级。
	minChoices = 2
	maxChoices = 255
	minLevels  = 2
	maxLevels  = 10
)

// Deps 是插件的外部依赖。
type Deps struct {
	// Registry 是 fixture 注册表。为空时插件自建一个只含本插件 fixture 的注册表；
	// 非空时插件把自己的 fixture 注册进去（同一注册表重复创建插件会因 fixture id 重复而 panic）。
	Registry *fixture.Registry
}

// Adapter 是 Decisions 协议插件，并发安全（创建后只读）。
type Adapter struct {
	reg *fixture.Registry
}

var _ adapter.ProtocolAdapter = (*Adapter)(nil)

// New 创建 Decisions 协议插件。内嵌 fixture 非法属于编程错误，会 panic。
func New(deps Deps) adapter.ProtocolAdapter {
	reg := deps.Registry
	if reg == nil {
		reg = fixture.NewRegistry()
	}
	set, err := Fixtures()
	if err != nil {
		panic(fmt.Sprintf("decisions：内嵌 fixture 非法：%v", err))
	}
	if err := reg.Register(set); err != nil {
		panic(fmt.Sprintf("decisions：注册 fixture 失败：%v", err))
	}
	return &Adapter{reg: reg}
}

func (a *Adapter) Protocol() domain.Protocol { return Protocol }
func (a *Adapter) Path() string              { return "/v1/decisions" }
func (a *Adapter) Limits() adapter.Limits {
	return adapter.Limits{MaxBodyBytes: MaxBodyBytes, MaxQuestions: MaxQuestions}
}

// metadataKeys 是 input 中不含调用方内容的协议元数据键（I-03：未穷举，见包注释）。
// 刻意不含 name（函数调用名）、arguments、output、text、content、refusal 等承载内容的键。
var metadataKeys = map[string]struct{}{
	"role": {}, "type": {}, "phase": {}, "status": {}, "detail": {},
	"mode": {}, "id": {}, "call_id": {}, "namespace": {},
}

// SkipKeys 返回抽取时需要跳过的元数据键（有序副本）。
func (a *Adapter) SkipKeys() []string {
	keys := make([]string, 0, len(metadataKeys))
	for k := range metadataKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// kindOf 把协议问题类型映射为标准问题类型；不认识时返回空。
func kindOf(sourceType string) domain.QuestionKind {
	switch sourceType {
	case typePredicate:
		return domain.KindBinary
	case typeChoice:
		return domain.KindCategorical
	case typeScore:
		return domain.KindOrdinal
	}
	return ""
}
