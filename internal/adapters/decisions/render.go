package decisions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// marshal 序列化为紧凑 JSON，不转义 HTML 字符（答案与请求中的文本应原样保留）。
func marshal(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// 只序列化本包构造的、由基本类型组成的值；失败属于编程错误。
		panic(fmt.Sprintf("decisions：序列化失败：%v", err))
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// nameOf 返回答案里的 name 字段：问题没有 name 时为 null。
func nameOf(d questionDef) *string {
	if !d.HasName {
		return nil
	}
	n := d.Name
	return &n
}

// 答案的线路格式。字段顺序固定，保证输出稳定。
type predicateAnswer struct {
	Type        string  `json:"type"`
	Name        *string `json:"name"`
	Probability float64 `json:"probability"`
}

type refusalAnswer struct {
	Type string  `json:"type"`
	Name *string `json:"name"`
}

type choiceProbability struct {
	Value       any     `json:"value"`
	Probability float64 `json:"probability"`
}

type choiceAnswer struct {
	Type          string              `json:"type"`
	Name          *string             `json:"name"`
	Choice        any                 `json:"choice"`
	Confidence    float64             `json:"confidence"`
	Probabilities []choiceProbability `json:"probabilities"`
}

type scoreProbability struct {
	Value       int     `json:"value"`
	Label       string  `json:"label"`
	Probability float64 `json:"probability"`
}

type scoreAnswer struct {
	Type          string             `json:"type"`
	Name          *string            `json:"name"`
	Score         float64            `json:"score"`
	Confidence    float64            `json:"confidence"`
	Probabilities []scoreProbability `json:"probabilities"`
}

func inUnit(f float64) bool { return f >= 0 && f <= 1 } // NaN 为假

// Render 把标准值渲染为问题 q 的协议答案（安全值、高风险值模板）。
// 渲染的是确定性的独热分布：选中项概率为 1、其余为 0、confidence 为 1。
// confidence 的取值是 DeLens 的约定（官方文档未规定其语义），不代表任何模型的真实置信度。
func (a *Adapter) Render(req *domain.ParsedRequest, q domain.Question, v domain.StandardValue) (adapter.Answer, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return adapter.Answer{}, err
	}
	return renderWith(defs, q, v)
}

// renderWith 与 Render 相同，但复用已解析的问题定义，避免对大请求体重复解析。
func renderWith(defs []questionDef, q domain.Question, v domain.StandardValue) (adapter.Answer, error) {
	d, err := defFor(defs, q)
	if err != nil {
		return adapter.Answer{}, err
	}
	if v.Kind != kindOf(d.Type) {
		return adapter.Answer{}, fmt.Errorf("标准值类型 %q 与问题类型 %q 不符", v.Kind, d.Type)
	}

	var raw json.RawMessage
	switch d.Type {
	case typePredicate:
		if !inUnit(v.Probability) {
			return adapter.Answer{}, fmt.Errorf("binary 概率 %v 超出 [0,1]", v.Probability)
		}
		raw = marshal(predicateAnswer{Type: typePredicate, Name: nameOf(d), Probability: v.Probability})

	case typeChoice:
		found := false
		probs := make([]choiceProbability, 0, len(d.Choices))
		for _, c := range d.Choices {
			p := 0.0
			if c == v.Selected { // string 与 bool 是不同类型：字符串 "true" 不等于布尔 true
				found, p = true, 1
			}
			probs = append(probs, choiceProbability{Value: c, Probability: p})
		}
		if !found {
			return adapter.Answer{}, fmt.Errorf("选中值不在问题的选项内")
		}
		raw = marshal(choiceAnswer{Type: typeChoice, Name: nameOf(d), Choice: v.Selected, Confidence: 1, Probabilities: probs})

	case typeScore:
		if v.Level < 0 || v.Level >= len(d.Levels) {
			return adapter.Answer{}, fmt.Errorf("等级 %d 超出 [0,%d)", v.Level, len(d.Levels))
		}
		probs := make([]scoreProbability, 0, len(d.Levels))
		for i, label := range d.Levels {
			p := 0.0
			if i == v.Level {
				p = 1
			}
			probs = append(probs, scoreProbability{Value: i, Label: label, Probability: p})
		}
		raw = marshal(scoreAnswer{Type: typeScore, Name: nameOf(d), Score: float64(v.Level), Confidence: 1, Probabilities: probs})

	default:
		return adapter.Answer{}, fmt.Errorf("未知问题类型 %q", d.Type)
	}
	return adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: raw}, nil
}

// isInteger 判断 JSON 数字是否为整数。
func isInteger(f float64) bool { return f == math.Trunc(f) && !math.IsInf(f, 0) }
