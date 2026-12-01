package risk

import (
	"strings"

	"github.com/EquentR/delens/internal/domain"
)

// DegradePolicy 是分类的降级策略（ADR-0007 第 4 条）。
type DegradePolicy string

const (
	// DegradeOpen 表示答案异常时视为未触发（Fail-Open）。
	DegradeOpen DegradePolicy = "open"
	// DegradeClose 表示答案异常时视为触发并采用高风险模板（Fail-Close）。
	DegradeClose DegradePolicy = "close"
)

// 标准层取值范围（OD-11）。
const (
	MinOrdinalLevels      = 2
	MaxOrdinalLevels      = 10
	MaxCategoricalOptions = 255
	// MaxSelectorLength 是回填目标问题选择器与问题档案题号的最大字符数。
	MaxSelectorLength = 256
)

// Category 是一个自定义分类：企业风险类别，经注入问题交给决策上游判定。
// 所有字段带稳定的 JSON 标签，供 jsonb 持久化与 CLI 导入使用。
type Category struct {
	// Code 唯一，正则 ^[a-z][a-z0-9_]{1,62}$；注入题号为 __delens_<code>。
	Code string `json:"code"`
	Name string `json:"name"`
	// Criteria 是判定标准，同时作为注入题的协议中立指令（可被逐协议覆盖）。
	// 仅作规则归类（Inject 为 false）时允许为空。
	Criteria string `json:"criteria"`
	Enabled  bool   `json:"enabled"`
	// Inject 控制该分类是否参与决策上游注入；false 时仅用于规则归类与审计分组（ADR-0010）。
	Inject bool `json:"inject"`
	// AlwaysInject 控制该分类在未命中任何规则且未命中盲测采样时是否仍始终注入上游（须在 Inject 为 true 时开启）。
	AlwaysInject bool `json:"always_inject"`
	// Priority 数值越大越优先（与规则一致）；同优先级按 code 升序。
	Priority int           `json:"priority"`
	Degrade  DegradePolicy `json:"degrade"`
	// Kind 是标准问题类型。
	Kind domain.QuestionKind `json:"kind"`
	// Question 是协议中立的问题定义（OD-02）。
	Question QuestionDef `json:"question"`
	// Overrides 是可选的逐协议覆盖，覆盖后选项集合与等级数必须与中立定义一致。
	Overrides map[domain.Protocol]Override `json:"overrides,omitempty"`
	// Backfill 是可选的显式回填映射（ADR-0010）；为 nil 时仅观测审计，不改写调用方响应。
	Backfill *Backfill `json:"backfill"`
}

// QuestionDef 是协议中立的问题定义：binary 无附加字段；categorical 有序选项；ordinal 有序等级及标签。
type QuestionDef struct {
	Options []Option `json:"options,omitempty"`
	Levels  []Level  `json:"levels,omitempty"`
}

// Option 是 categorical 的一个选项。Value 为 string 或 bool。
type Option struct {
	Value       any    `json:"value"`
	Description string `json:"description,omitempty"`
}

// Level 是 ordinal 的一个等级；等级顺序由低到高，下标从 0 开始。
type Level struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Override 是某协议下的问题覆盖：可换指令、选项的顺序与描述、等级的标签与描述，
// 但选项集合与等级数必须与中立定义一致。
type Override struct {
	Instructions string   `json:"instructions,omitempty"`
	Options      []Option `json:"options,omitempty"`
	Levels       []Level  `json:"levels,omitempty"`
}

// Spec 返回分类在协议 p 下用于注入的问题定义：应用该协议的覆盖，没有覆盖时用中立定义。
// 返回值与分类不共享切片。分类应先通过 ValidateCategory。
func (c Category) Spec(p domain.Protocol) domain.QuestionSpec {
	spec := domain.QuestionSpec{Code: c.Code, Kind: c.Kind, Instructions: c.Criteria}
	options, levels := c.Question.Options, c.Question.Levels
	if o, ok := c.Overrides[p]; ok {
		if strings.TrimSpace(o.Instructions) != "" {
			spec.Instructions = o.Instructions
		}
		if len(o.Options) > 0 {
			options = o.Options
		}
		if len(o.Levels) > 0 {
			levels = o.Levels
		}
	}
	for _, o := range options {
		spec.Options = append(spec.Options, domain.OptionSpec{Value: o.Value, Description: o.Description})
	}
	for _, l := range levels {
		spec.Levels = append(spec.Levels, domain.LevelSpec{Label: l.Label, Description: l.Description})
	}
	return spec
}

// 已知协议。新增协议插件时在此登记，覆盖与问题档案才能引用它。
var knownProtocols = map[domain.Protocol]bool{
	domain.ProtocolSystemOne: true,
	domain.ProtocolDecisions: true,
}

func validKind(k domain.QuestionKind) bool {
	switch k {
	case domain.KindBinary, domain.KindCategorical, domain.KindOrdinal:
		return true
	}
	return false
}
