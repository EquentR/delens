package decisions

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/EquentR/delens/internal/domain"
)

// questionDef 是请求中一个问题的定义（仅保留 Render、ToStandard 需要的部分）。
type questionDef struct {
	Type    string
	Name    string
	HasName bool
	// Choices 是 choice 的有序选项值，string 或 bool。
	Choices []any
	// Levels 是 score 的有序等级标签。
	Levels []string
}

// analyzeQuestion 解析并校验一个问题。通过 s 报告透传原因；问题类型未知时只返回类型与名称。
func analyzeQuestion(node any, s *issues) questionDef {
	m, ok := node.(map[string]any)
	if !ok {
		s.add(domain.ReasonUnparseable)
		return questionDef{}
	}

	var def questionDef
	if raw, present := m["name"]; present {
		name, isStr := raw.(string)
		if !isStr {
			s.add(domain.ReasonUnparseable)
		} else {
			def.Name, def.HasName = name, true
			if domain.IsInjectedID(name) {
				s.add(domain.ReasonUnsupportedFeature)
			}
		}
	}

	t, isStr := m["type"].(string)
	if !isStr {
		s.add(domain.ReasonUnparseable)
		return def
	}
	def.Type = t
	if kindOf(t) == "" {
		s.add(domain.ReasonUnknownQuestionType)
		return def
	}

	allowed := map[string]bool{"type": true, "name": true, "instructions": true}
	switch t {
	case typeChoice:
		allowed["choices"] = true
	case typeScore:
		allowed["levels"] = true
	}
	for k := range m {
		if !allowed[k] {
			s.add(domain.ReasonUnsupportedFeature)
		}
	}

	checkInstructions(m["instructions"], s)

	switch t {
	case typeChoice:
		def.Choices = analyzeChoices(m["choices"], s)
	case typeScore:
		def.Levels = analyzeLevels(m["levels"], s)
	}
	return def
}

// checkInstructions 要求 instructions 为字符串或非空的内容片段数组；含图片的片段不支持。
func checkInstructions(v any, s *issues) {
	switch n := v.(type) {
	case string:
	case []any:
		if len(n) == 0 {
			s.add(domain.ReasonUnparseable)
		}
		for _, part := range n {
			pm, ok := part.(map[string]any)
			if !ok {
				s.add(domain.ReasonUnparseable)
				continue
			}
			switch pm["type"] {
			case "input_text", "input_json":
			default: // input_image 及未核实的片段类型
				s.add(domain.ReasonUnsupportedFeature)
			}
			for k := range pm {
				if _, bad := unsupportedInputKeys[k]; bad {
					s.add(domain.ReasonUnsupportedFeature)
				}
			}
		}
	default:
		s.add(domain.ReasonUnparseable) // 缺失或类型错误
	}
}

func analyzeChoices(v any, s *issues) []any {
	list, ok := v.([]any)
	if !ok || len(list) < minChoices || len(list) > maxChoices {
		s.add(domain.ReasonUnparseable)
		return nil
	}
	values := make([]any, 0, len(list))
	seen := map[any]bool{} // 键为 string 或 bool，类型不同即不同值
	for _, item := range list {
		im, ok := item.(map[string]any)
		if !ok {
			s.add(domain.ReasonUnparseable)
			return nil
		}
		for k := range im {
			if k != "value" && k != "description" {
				s.add(domain.ReasonUnsupportedFeature)
			}
		}
		val := im["value"]
		switch val.(type) {
		case string, bool:
		default:
			s.add(domain.ReasonUnparseable)
			return nil
		}
		if seen[val] {
			s.add(domain.ReasonUnparseable)
		}
		seen[val] = true
		if d, present := im["description"]; present {
			if _, isStr := d.(string); !isStr {
				s.add(domain.ReasonUnparseable)
			}
		}
		values = append(values, val)
	}
	return values
}

func analyzeLevels(v any, s *issues) []string {
	list, ok := v.([]any)
	if !ok || len(list) < minLevels || len(list) > maxLevels {
		s.add(domain.ReasonUnparseable)
		return nil
	}
	labels := make([]string, 0, len(list))
	for _, item := range list {
		im, ok := item.(map[string]any)
		if !ok {
			s.add(domain.ReasonUnparseable)
			return nil
		}
		for k := range im {
			if k != "label" && k != "description" {
				s.add(domain.ReasonUnsupportedFeature)
			}
		}
		label, isStr := im["label"].(string)
		if !isStr {
			s.add(domain.ReasonUnparseable)
			return nil
		}
		if d, present := im["description"]; present {
			if _, isStr := d.(string); !isStr {
				s.add(domain.ReasonUnparseable)
			}
		}
		labels = append(labels, label)
	}
	return labels
}

// questionDefs 从请求体中重新解析全部问题定义（供 Inject、Render、ToStandard 使用）。
// 请求体已被 Parse 校验过；注入后的请求体含注入题，同样可解析。
func questionDefs(raw []byte) ([]questionDef, error) {
	var env struct {
		Questions []any `json:"questions"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	var s issues
	defs := make([]questionDef, len(env.Questions))
	for i, q := range env.Questions {
		defs[i] = analyzeQuestion(q, &s)
	}
	// 这里只关心能否得到定义；注入题占用保留前缀会触发 UNSUPPORTED_FEATURE，属正常情形。
	if s.worst == domain.ReasonUnparseable {
		return nil, errors.New("请求体中的问题定义无法解析")
	}
	return defs, nil
}

// defFor 按题序下标取问题定义，并核对题号与类型。
func defFor(defs []questionDef, q domain.Question) (questionDef, error) {
	if q.Index < 0 || q.Index >= len(defs) {
		return questionDef{}, fmt.Errorf("题序下标 %d 不存在", q.Index)
	}
	d := defs[q.Index]
	if d.Name != q.ID || d.Type != q.SourceType {
		return questionDef{}, fmt.Errorf("题序下标 %d 的题号或类型与请求不符", q.Index)
	}
	return d, nil
}
