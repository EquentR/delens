package decisions

import (
	"encoding/json"
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// 注入题的线路格式（字段顺序固定）。
type injectedQuestion struct {
	Type         string       `json:"type"`
	Name         string       `json:"name"`
	Instructions string       `json:"instructions"`
	Choices      []choiceWire `json:"choices,omitempty"`
	Levels       []levelWire  `json:"levels,omitempty"`
}

type choiceWire struct {
	Value       any    `json:"value"`
	Description string `json:"description,omitempty"`
}

type levelWire struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// renderSpec 把协议无关的问题定义渲染为 Decisions 问题，约束与官方文档一致。
func renderSpec(sp domain.QuestionSpec) (injectedQuestion, error) {
	q := injectedQuestion{Name: domain.InjectedID(sp.Code), Instructions: sp.Instructions}
	switch sp.Kind {
	case domain.KindBinary:
		q.Type = typePredicate
	case domain.KindCategorical:
		q.Type = typeChoice
		if n := len(sp.Options); n < minChoices || n > maxChoices {
			return q, fmt.Errorf("分类 %q：选项数 %d 超出 [%d,%d]", sp.Code, n, minChoices, maxChoices)
		}
		seen := map[any]bool{}
		for _, o := range sp.Options {
			switch o.Value.(type) {
			case string, bool:
			default:
				return q, fmt.Errorf("分类 %q：选项值必须是字符串或布尔", sp.Code)
			}
			if seen[o.Value] {
				return q, fmt.Errorf("分类 %q：选项值重复", sp.Code)
			}
			seen[o.Value] = true
			q.Choices = append(q.Choices, choiceWire{Value: o.Value, Description: o.Description})
		}
	case domain.KindOrdinal:
		q.Type = typeScore
		if n := len(sp.Levels); n < minLevels || n > maxLevels {
			return q, fmt.Errorf("分类 %q：等级数 %d 超出 [%d,%d]", sp.Code, n, minLevels, maxLevels)
		}
		for _, l := range sp.Levels {
			q.Levels = append(q.Levels, levelWire{Label: l.Label, Description: l.Description})
		}
	default:
		return q, fmt.Errorf("分类 %q：不支持的标准问题类型 %q", sp.Code, sp.Kind)
	}
	return q, nil
}

// Inject 把 specs 渲染为 Decisions 问题并按顺序追加到题序末尾；请求的其余内容不变。
// 注入后的请求体不能再经 Parse 区分注入题与调用方题（它们占用保留前缀），所以直接返回带
// Injected 标记的解析结果。
func (a *Adapter) Inject(req *domain.ParsedRequest, specs []domain.QuestionSpec) (*domain.ParsedRequest, error) {
	return a.Rewrite(req, specs, nil)
}

// Rewrite 构造替换模式的上游请求：跳过 excludeCallerIndices 指定的调用方原题下标，
// 保留其余调用方原题，并把 specs 渲染为 Decisions 问题追加到题序末尾。
func (a *Adapter) Rewrite(req *domain.ParsedRequest, specs []domain.QuestionSpec, excludeCallerIndices []int) (*domain.ParsedRequest, error) {
	if req.Passthrough {
		return nil, adapter.ErrPassthrough
	}
	excluded := make(map[int]struct{}, len(excludeCallerIndices))
	for _, idx := range excludeCallerIndices {
		if idx < 0 || idx >= len(req.Questions) || req.Questions[idx].Injected {
			return nil, fmt.Errorf("被替换的下标 %d 不是有效的调用方问题", idx)
		}
		excluded[idx] = struct{}{}
	}
	keptCount := len(req.Questions) - len(excluded)
	if keptCount+len(specs) > MaxQuestions {
		return nil, adapter.ErrBudgetExceeded
	}
	if keptCount+len(specs) == 0 {
		return nil, fmt.Errorf("重写后的请求没有任何问题")
	}

	added := make([]injectedQuestion, 0, len(specs))
	seen := map[string]bool{}
	for _, sp := range specs {
		if sp.Code == "" {
			return nil, fmt.Errorf("注入题的分类 code 不能为空")
		}
		if seen[sp.Code] {
			return nil, fmt.Errorf("分类 code %q 重复", sp.Code)
		}
		seen[sp.Code] = true
		q, err := renderSpec(sp)
		if err != nil {
			return nil, err
		}
		added = append(added, q)
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(req.Raw, &root); err != nil {
		return nil, fmt.Errorf("请求体无法解析：%w", err)
	}
	var questions []json.RawMessage
	if err := json.Unmarshal(root["questions"], &questions); err != nil {
		return nil, fmt.Errorf("请求体的 questions 无法解析：%w", err)
	}
	if len(excluded) > 0 && len(questions) != len(req.Questions) {
		return nil, fmt.Errorf("请求体题目数与解析结果不一致")
	}

	out := *req
	keptRaw := make([]json.RawMessage, 0, keptCount+len(added))
	out.Questions = make([]domain.Question, 0, keptCount+len(added))
	for i, rawQ := range questions {
		if _, skip := excluded[i]; skip {
			continue
		}
		keptRaw = append(keptRaw, rawQ)
		if i < len(req.Questions) {
			q := req.Questions[i]
			q.Index = len(out.Questions)
			out.Questions = append(out.Questions, q)
		}
	}
	for _, q := range added {
		keptRaw = append(keptRaw, marshal(q))
		out.Questions = append(out.Questions, domain.Question{
			ID: q.Name, Index: len(out.Questions), SourceType: q.Type, Kind: kindOf(q.Type), Injected: true,
		})
	}
	raw, err := replaceTopField(req.Raw, "questions", marshal(keptRaw))
	if err != nil {
		return nil, fmt.Errorf("请求体的 questions 无法替换：%w", err)
	}
	out.Raw = raw
	return &out, nil
}
