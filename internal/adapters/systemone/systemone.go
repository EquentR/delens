// Package systemone 是 System One 协议（POST /v1/systemone）的协议插件。
//
// 请求为 model + state + questions（对象，题号由调用方指定）；响应为 model + answers（按题号）
// + usage。本插件覆盖 noul、choice、score 三种已核实的问题类型，其余内容（box、图片、
// multipart、流式、超出已核实子集的结构）一律标记透传，不注入、不短路（ADR-0007 第 6 条）。
//
// 已知信息缺口（见 docs/plans/phase-1-implementation.md §5.7）：
//   - I-01：没有真实抓包，全部 fixture 为 doc-derived（源自官方 OpenAPI 示例），错误体
//     （400/401/413/429/5xx）未核实，保持 pending；本地错误体仅采用 OpenAPI 公开的 detail
//     形状，不承诺字节级兼容。
//   - I-04：score 等级数范围三处不一致（TypeSafe OpenAPI 1–10、另一份上游文档 2–255），本插件只对
//     共同子集 2–10 声明已核实，范围外的 score 题整体透传。
//
// 标准层映射 ToStandard/FromStandard 的完整规则属于 TASK-12；本包的 ToStandard 仅是供
// 一致性套件与安全响应往返校验使用的最小实现（见 tostandard.go）。
package systemone

import (
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

const (
	// MaxBodyBytes 是请求体上限（1 MiB）。
	MaxBodyBytes = 1 << 20
	// MaxQuestions 是单请求总题数上限（含注入题）。
	MaxQuestions = 16

	// 协议问题类型。
	typeNoul   = "noul"
	typeChoice = "choice"
	typeScore  = "score"
	typeBox    = "box"

	// score 等级数的已核实范围（共同子集，I-04）。
	minScoreLevels = 2
	maxScoreLevels = 10
	// choice 选项数范围（两处文档一致）。
	maxChoices = 255
)

// Deps 是插件的外部依赖。
type Deps struct {
	// Registry 是 fixture 注册表。为空时插件自建一个只含本插件 fixture 的注册表；
	// 非空时插件把自己的 fixture 注册进去（同一注册表重复创建插件会因 fixture id 重复而 panic）。
	Registry *fixture.Registry
}

// Adapter 是 System One 协议插件，并发安全（创建后只读）。
type Adapter struct {
	reg *fixture.Registry
}

var _ adapter.ProtocolAdapter = (*Adapter)(nil)

// New 创建 System One 协议插件。内嵌 fixture 非法属于编程错误，会 panic。
func New(deps Deps) adapter.ProtocolAdapter {
	reg := deps.Registry
	if reg == nil {
		reg = fixture.NewRegistry()
	}
	set, err := Fixtures()
	if err != nil {
		panic(fmt.Sprintf("systemone：内嵌 fixture 非法：%v", err))
	}
	if err := reg.Register(set); err != nil {
		panic(fmt.Sprintf("systemone：注册 fixture 失败：%v", err))
	}
	return &Adapter{reg: reg}
}

func (a *Adapter) Protocol() domain.Protocol { return Protocol }
func (a *Adapter) Path() string              { return "/v1/systemone" }
func (a *Adapter) Limits() adapter.Limits {
	return adapter.Limits{MaxBodyBytes: MaxBodyBytes, MaxQuestions: MaxQuestions}
}

// SkipKeys 返回空清单：System One 的 state 全部是调用方内容，没有协议元数据键，
// 跳过任何键都会让被跳过的内容绕过规则扫描。
func (a *Adapter) SkipKeys() []string { return []string{} }

// kindOf 把协议问题类型映射为标准问题类型；不认识时返回空。
func kindOf(sourceType string) domain.QuestionKind {
	switch sourceType {
	case typeNoul:
		return domain.KindBinary
	case typeChoice:
		return domain.KindCategorical
	case typeScore:
		return domain.KindOrdinal
	}
	return ""
}
