package systemone

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// field 是 JSON 对象中的一个成员，保留书写顺序与原始值。
type field struct {
	Key string
	Raw json.RawMessage
}

var errNotObject = errors.New("不是 JSON 对象")

// orderedFields 按书写顺序读取一个 JSON 对象的成员。值保持原样（不重新编码）。
// 输入必须是单个对象，否则返回错误。重复键原样保留（由 hasDuplicateKeys 另行检测）。
func orderedFields(raw []byte) ([]field, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errNotObject
	}
	fields := []field{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errNotObject
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		fields = append(fields, field{Key: key, Raw: v})
	}
	if _, err := dec.Token(); err != nil { // 结束的 }
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("JSON 之后有多余内容")
	}
	return fields, nil
}

// hasDuplicateKeys 判断合法 JSON 文档的任何一层对象是否含重复键。
//
// 重复键会让不同解析器取到不同的值：DeLens 抽取与审计看到的内容可能与决策上游实际
// 评估的内容不同。规格只要求对顶层、题号表、题目对象拒绝重复键，这里对整个文档（含 state）
// 统一检查——只会使请求被透传，不会放行，因此更严格是安全的。
// 调用方须先保证输入是合法 JSON。
func hasDuplicateKeys(raw []byte) bool {
	type frame struct {
		obj     bool
		wantKey bool
		keys    map[string]struct{}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var stack []frame
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].obj {
			stack[n-1].wantKey = true
		}
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return false // io.EOF；合法 JSON 不会出现其他错误
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				stack = append(stack, frame{obj: true, wantKey: true, keys: map[string]struct{}{}})
			case '[':
				stack = append(stack, frame{})
			default: // '}' 或 ']'
				stack = stack[:len(stack)-1]
				valueDone()
			}
			continue
		}
		if n := len(stack); n > 0 && stack[n-1].obj && stack[n-1].wantKey {
			key, _ := tok.(string)
			if _, dup := stack[n-1].keys[key]; dup {
				return true
			}
			stack[n-1].keys[key] = struct{}{}
			stack[n-1].wantKey = false
			continue
		}
		valueDone()
	}
}

// foldsToOneOf 判断 key 是否与 known 中某个名字仅大小写不同（但不完全相等）。
// 参考实现对已知字段名大小写敏感，大小写错误的字段视为结构无效。
func foldsToOneOf(key string, known ...string) bool {
	for _, k := range known {
		if key != k && strings.EqualFold(key, k) {
			return true
		}
	}
	return false
}
