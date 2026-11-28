package decisions

import (
	"bytes"
	"encoding/json"

	"github.com/EquentR/delens/internal/domain"
)

// rank 给透传原因排序：同时存在多个原因时取最严重者，保证结果确定。
// 结构无效 > 不支持的特性 > 未知问题类型。
func rank(r domain.RouteReason) int {
	switch r {
	case domain.ReasonUnparseable:
		return 3
	case domain.ReasonUnsupportedFeature:
		return 2
	case domain.ReasonUnknownQuestionType:
		return 1
	}
	return 0
}

// issues 收集解析中发现的透传原因，只保留最严重的一个。原因不携带请求原文。
type issues struct{ worst domain.RouteReason }

func (s *issues) add(r domain.RouteReason) {
	if rank(r) > rank(s.worst) {
		s.worst = r
	}
}

// decodeTree 把 JSON 解码为 any 树，并报告任意层级是否出现重复键。
// 重复键会让"抽取看到的内容"与"上游看到的内容"不一致（解析器通常取首个或末个），
// 是绕过扫描的经典手法，所以一律按 UNPARSEABLE 透传，不短路。
// 调用前须已通过 json.Valid。
func decodeTree(body []byte) (v any, dup bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	v, err = readValue(dec, &dup)
	return v, dup, err
}

func readValue(dec *json.Decoder, dup *bool) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil // string、float64、bool、nil
	}
	switch d {
	case '{':
		m := map[string]any{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key := kt.(string)
			if _, exists := m[key]; exists {
				*dup = true
			}
			val, err := readValue(dec, dup)
			if err != nil {
				return nil, err
			}
			m[key] = val
		}
		if _, err := dec.Token(); err != nil { // '}'
			return nil, err
		}
		return m, nil
	default: // '['
		arr := []any{}
		for dec.More() {
			val, err := readValue(dec, dup)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil { // ']'
			return nil, err
		}
		return arr, nil
	}
}

// 顶层字段：必填 model、input、questions；其余为可选且被保留并透传的字段。
// 任何不在此列的顶层字段（如 stream）都属于未核实的特性。
var optionalTopLevel = map[string]func(any) bool{
	"prompt_cache_key":     isStringOrNull,
	"prompt_cache_options": isObjectOrNull,
	"safety_identifier":    isStringOrNull,
}

func isStringOrNull(v any) bool {
	if v == nil {
		return true
	}
	_, ok := v.(string)
	return ok
}

func isObjectOrNull(v any) bool {
	if v == nil {
		return true
	}
	_, ok := v.(map[string]any)
	return ok
}

// 官方文档列出的输入项/内容片段 type。其余值（input_image、input_file、input_audio、
// item_reference 等）属于未核实的特性，整请求透传。
var knownInputTypes = map[string]struct{}{
	"message": {}, "input_text": {}, "input_json": {}, "output_text": {}, "refusal": {},
	"function_call": {}, "function_call_output": {},
	"custom_tool_call": {}, "custom_tool_call_output": {},
}

// 出现这些键说明输入含图片/文件/音频，暂不支持。
var unsupportedInputKeys = map[string]struct{}{
	"image_url": {}, "file_id": {}, "file_data": {}, "file_url": {}, "input_audio": {},
}

// escapedKeyPrefix 用于转义 input_json.data 内与元数据键同名的键：
// data 里的 role/type 等是调用方数据，不是协议元数据，必须保持可被扫描。
const escapedKeyPrefix = "\x00data:"

// scanInput 遍历 input 树：检查是否含不支持的特性，并就地转义 input_json.data 中的键。
// 返回可交给抽取器的载荷（即原树）。
func scanInput(node any, s *issues) any {
	switch n := node.(type) {
	case map[string]any:
		if t, ok := n["type"]; ok {
			ts, isStr := t.(string)
			if !isStr {
				s.add(domain.ReasonUnparseable)
			} else if _, known := knownInputTypes[ts]; !known {
				s.add(domain.ReasonUnsupportedFeature)
			}
		}
		isJSONPart := n["type"] == "input_json"
		for k, v := range n {
			if _, bad := unsupportedInputKeys[k]; bad {
				s.add(domain.ReasonUnsupportedFeature)
			}
			if isJSONPart && k == "data" {
				n[k] = escapeMetadataKeys(v)
				continue
			}
			n[k] = scanInput(v, s)
		}
	case []any:
		for i := range n {
			n[i] = scanInput(n[i], s)
		}
	}
	return node
}

// escapeMetadataKeys 返回键被转义后的副本：与元数据键同名的键加前缀，值原样保留。
func escapeMetadataKeys(node any) any {
	switch n := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(n))
		for k, v := range n {
			if _, meta := metadataKeys[k]; meta {
				k = escapedKeyPrefix + k
			}
			// 极端情况下转义后的键可能与既有键相撞；追加后缀以免丢失任何内容。
			for {
				if _, taken := out[k]; !taken {
					break
				}
				k += "~"
			}
			out[k] = escapeMetadataKeys(v)
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			out[i] = escapeMetadataKeys(v)
		}
		return out
	}
	return node
}
