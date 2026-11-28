package systemone

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// qdef 是请求体中一个问题的定义（只保留渲染与校验答案所需的部分）。
type qdef struct {
	ID   string
	Type string
	// Choices 是 choice 的选项名，按请求书写顺序。
	Choices []string
	// Levels 是 score 各等级的描述（原始 JSON 字符串），索引即等级。
	Levels []json.RawMessage
}

// questionDefs 按书写顺序解析请求体中的全部问题定义。req.Raw 必须是已通过 Parse 校验
// 或由 Inject 改写得到的请求体；结构不符时返回错误。
func questionDefs(raw []byte) ([]qdef, error) {
	top, err := orderedFields(raw)
	if err != nil {
		return nil, fmt.Errorf("请求体不是 JSON 对象：%w", err)
	}
	var qs []field
	for _, f := range top {
		if f.Key == "questions" {
			if qs, err = orderedFields(f.Raw); err != nil {
				return nil, fmt.Errorf("questions 不是 JSON 对象：%w", err)
			}
			break
		}
	}
	if len(qs) == 0 {
		return nil, fmt.Errorf("请求体缺少 questions")
	}

	defs := make([]qdef, 0, len(qs))
	for _, q := range qs {
		fields, err := orderedFields(q.Raw)
		if err != nil {
			return nil, fmt.Errorf("题 %q 不是 JSON 对象：%w", q.Key, err)
		}
		d := qdef{ID: q.Key}
		var criteria json.RawMessage
		for _, f := range fields {
			switch f.Key {
			case "type":
				_ = json.Unmarshal(f.Raw, &d.Type)
			case "criteria":
				criteria = f.Raw
			}
		}
		switch d.Type {
		case typeChoice:
			opts, err := orderedFields(criteria)
			if err != nil {
				return nil, fmt.Errorf("题 %q 的 criteria 不是对象：%w", q.Key, err)
			}
			for _, o := range opts {
				d.Choices = append(d.Choices, o.Key)
			}
		case typeScore:
			if err := json.Unmarshal(criteria, &d.Levels); err != nil {
				return nil, fmt.Errorf("题 %q 的 criteria 不是数组：%w", q.Key, err)
			}
		}
		defs = append(defs, d)
	}
	return defs, nil
}

// kv 是有序 JSON 对象的一个成员。
type kv struct {
	Key string
	Val json.RawMessage
}

// encodeObject 按给定顺序编码 JSON 对象。
func encodeObject(items []kv) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, it := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(marshal(it.Key))
		buf.WriteByte(':')
		buf.Write(it.Val)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// marshal 编码 v，不转义 HTML 字符。入参均为字符串、数字等必定可编码的值。
func marshal(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(fmt.Sprintf("systemone：编码 JSON 失败：%v", err))
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}
