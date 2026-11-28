package systemone

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// defFor 取出 q 在请求体中的定义，并校验题序下标、题号与协议类型一致。
func defFor(defs []qdef, q domain.Question) (qdef, error) {
	if q.Index < 0 || q.Index >= len(defs) {
		return qdef{}, fmt.Errorf("题序下标 %d 不存在", q.Index)
	}
	d := defs[q.Index]
	if d.ID != q.ID {
		return qdef{}, fmt.Errorf("题序 %d 的题号与请求不符", q.Index)
	}
	if q.SourceType != "" && d.Type != q.SourceType {
		return qdef{}, fmt.Errorf("题序 %d 的类型与请求不符", q.Index)
	}
	return d, nil
}

// choiceKey 把 categorical 的选中值序列化为 choice 的选项键（string 原样，bool 为 "true"/"false"）。
func choiceKey(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}

// Render 把标准值渲染为问题 q 的 System One 答案：noul 为概率；choice、score 为独热分布，
// confidence 取 1（由选中值构造的确定性答案）。值与问题定义不符时返回错误。
func (a *Adapter) Render(req *domain.ParsedRequest, q domain.Question, v domain.StandardValue) (adapter.Answer, error) {
	defs, err := questionDefs(req.Raw)
	if err != nil {
		return adapter.Answer{}, err
	}
	return renderWith(defs, q, v)
}

func renderWith(defs []qdef, q domain.Question, v domain.StandardValue) (adapter.Answer, error) {
	d, err := defFor(defs, q)
	if err != nil {
		return adapter.Answer{}, err
	}
	kind := kindOf(d.Type)
	if kind == "" {
		return adapter.Answer{}, fmt.Errorf("题 %q 的类型 %q 不支持渲染", d.ID, d.Type)
	}
	if v.Kind != kind {
		return adapter.Answer{}, fmt.Errorf("题 %q 需要 %s 类型的值，实际 %q", d.ID, kind, v.Kind)
	}

	var raw json.RawMessage
	switch d.Type {
	case typeNoul:
		if !(v.Probability >= 0 && v.Probability <= 1) {
			return adapter.Answer{}, fmt.Errorf("题 %q 的 noul 概率 %v 超出 [0,1]", d.ID, v.Probability)
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeNoul)},
			{"noul", marshal(v.Probability)},
		})
	case typeChoice:
		sel, ok := choiceKey(v.Selected)
		if !ok {
			return adapter.Answer{}, fmt.Errorf("题 %q 的选中值类型 %T 不受支持", d.ID, v.Selected)
		}
		probs := make([]kv, 0, len(d.Choices))
		found := false
		for _, c := range d.Choices {
			p := 0
			if c == sel {
				p, found = 1, true
			}
			probs = append(probs, kv{c, marshal(p)})
		}
		if !found {
			return adapter.Answer{}, fmt.Errorf("题 %q 的选中值不在选项内", d.ID)
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeChoice)},
			{"choice", marshal(sel)},
			{"confidence", marshal(1)},
			{"probabilities", encodeObject(probs)},
		})
	case typeScore:
		n := len(d.Levels)
		if v.Level < 0 || v.Level >= n {
			return adapter.Answer{}, fmt.Errorf("题 %q 的等级 %d 超出 [0,%d)", d.ID, v.Level, n)
		}
		legend := make([]kv, 0, n)
		probs := make([]kv, 0, n)
		for i := 0; i < n; i++ {
			p := 0
			if i == v.Level {
				p = 1
			}
			legend = append(legend, kv{strconv.Itoa(i), d.Levels[i]})
			probs = append(probs, kv{strconv.Itoa(i), marshal(p)})
		}
		raw = encodeObject([]kv{
			{"type", marshal(typeScore)},
			{"score", marshal(v.Level)},
			{"confidence", marshal(1)},
			{"legend", encodeObject(legend)},
			{"probabilities", encodeObject(probs)},
		})
	}
	return adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: raw}, nil
}
