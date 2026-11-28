package decisions

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// replaceTopField 把 JSON 对象顶层字段 key 的值替换为 value，其余成员保持原值与书写顺序。
// 字段不存在时返回错误。不用 map 重编码，因为那会按字母序重排顶层字段，违反"除追加/剥离外
// 不改动调用方内容"的约定（ADR-0007）。
func replaceTopField(raw []byte, key string, value json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("不是 JSON 对象")
	}
	var out bytes.Buffer
	out.WriteByte('{')
	found := false
	first := true
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := kt.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if k == key {
			v = value
			found = true
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.Write(marshal(k))
		out.WriteByte(':')
		out.Write(v)
	}
	if !found {
		return nil, fmt.Errorf("缺少字段 %q", key)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
