package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
)

// 导入/导出文件格式（ADR-0008 / ADR-0010）：一个 JSON 对象，三个可选的节与可选全局注入模式。
//
//	{
//	  "schema_version": 1,
//	  "injection_mode": "append",
//	  "rules":      [ {id, kind, pattern, enabled, category_code, priority} ],
//	  "categories": [ risk.Category 的 JSON 形状 ],
//	  "profiles":   [ risk.Profile 的 JSON 形状 ]
//	}
//
// 解析是严格的：未知字段（含大小写不同的键）、重复键、缺少 enabled 一律拒绝，
// 且一次列出全部问题。密钥、原始请求文本与 OIDC 配置没有对应字段，因此无法通过本入口写入。

// ConfigSchemaVersion 是当前支持的文件格式版本。
const ConfigSchemaVersion = 1

// MaxConfigFileBytes 是导入文件大小上限，防止误把大文件当配置读入内存。
const MaxConfigFileBytes = 16 << 20

// FileRule 是文件中的一条规则。rules.Definition 没有 JSON 标签，且文件需要稳定的 snake_case 键。
type FileRule struct {
	ID           string     `json:"id"`
	Kind         rules.Kind `json:"kind"`
	Pattern      string     `json:"pattern"`
	Enabled      *bool      `json:"enabled"` // 必须显式给出：省略不能悄悄等同于禁用
	CategoryCode string     `json:"category_code,omitempty"`
	Priority     int        `json:"priority,omitempty"`
}

// FileDoc 是整个文件。节用指针区分“缺失”与“空数组”。
type FileDoc struct {
	SchemaVersion   *int                  `json:"schema_version,omitempty"`
	InjectionMode   *domain.InjectionMode `json:"injection_mode,omitempty"`
	BlindSampleRate *float64              `json:"blind_sample_rate,omitempty"`
	Rules           *[]FileRule           `json:"rules"`
	Categories      *[]risk.Category      `json:"categories"`
	Profiles        *[]risk.Profile       `json:"profiles"`
}

// ConfigDoc 是解析后的文件：配置集，以及各节是否在文件中出现（--prune 只作用于出现的节）。
type ConfigDoc struct {
	Set                                                                        ConfigSet
	HasRules, HasCategories, HasProfiles, HasInjectionMode, HasBlindSampleRate bool
}

// requiredKeys 列出必须显式出现的键。
var requiredKeys = map[reflect.Type][]string{
	reflect.TypeOf(FileRule{}):      {"enabled"},
	reflect.TypeOf(risk.Category{}): {"enabled"},
}

// sensitiveHints 是疑似密钥、原文或 OIDC 配置的字段名片段（小写匹配），用于给出更明确的拒绝说明。
// 只保留高置信度的敏感词，避免误报含通用词（text、content 等）的合法字段。
var sensitiveHints = []string{
	"key", "secret", "token", "passw", "credential", "auth", "bearer", "cookie",
	"oidc", "issuer", "client", "raw", "body", "prompt", "payload", "request", "response", "message",
}

func looksSensitive(name string) bool {
	n := strings.ToLower(name)
	for _, h := range sensitiveHints {
		if strings.Contains(n, h) {
			return true
		}
	}
	return false
}

// ParseConfigFile 严格解析导入文件，返回配置集与全部问题（问题非空时配置集不可用）。
// 问题说明中的路径用 节[序号]，序号从 1 开始；说明不回显字段取值。
func ParseConfigFile(data []byte) (ConfigDoc, []string) {
	// ADR-0008 A.1：多余内容均拒绝；UTF-8 BOM 是多余字节，报错而非静默剥除。
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		return ConfigDoc{}, []string{"文件以 UTF-8 BOM 开头，请以无 BOM 的 UTF-8 编码保存"}
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return ConfigDoc{}, []string{"文件为空"}
	}

	var generic any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return ConfigDoc{}, []string{fmt.Sprintf("JSON 语法错误：%v", err)}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ConfigDoc{}, []string{"JSON 语法错误：顶层值之后还有多余内容"}
	}
	if _, ok := generic.(map[string]any); !ok {
		return ConfigDoc{}, []string{"顶层必须是 JSON 对象"}
	}

	var problems []string
	scanDuplicateKeys(data, &problems)
	checkSchema(generic, reflect.TypeOf(FileDoc{}), "", &problems)
	if len(problems) > 0 {
		return ConfigDoc{}, problems
	}

	var doc FileDoc
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&doc); err != nil {
		return ConfigDoc{}, []string{fmt.Sprintf("文件内容与格式不符：%v", err)}
	}
	if doc.SchemaVersion != nil && *doc.SchemaVersion != ConfigSchemaVersion {
		return ConfigDoc{}, []string{fmt.Sprintf("schema_version %d 不受支持，当前只支持 %d", *doc.SchemaVersion, ConfigSchemaVersion)}
	}
	if doc.InjectionMode != nil && !domain.ValidInjectionMode(*doc.InjectionMode) {
		return ConfigDoc{}, []string{fmt.Sprintf("injection_mode %q 不合法，只能是 append、replace 或 full_replace", *doc.InjectionMode)}
	}
	if doc.BlindSampleRate != nil && !ValidSampleRate(*doc.BlindSampleRate) {
		return ConfigDoc{}, []string{fmt.Sprintf("blind_sample_rate %v 不合法，必须是 0 到 1 之间的有限数字", *doc.BlindSampleRate)}
	}

	var out ConfigDoc
	if doc.InjectionMode != nil {
		out.HasInjectionMode = true
		out.Set.InjectionMode = *doc.InjectionMode
	}
	if doc.BlindSampleRate != nil {
		out.HasBlindSampleRate = true
		r := *doc.BlindSampleRate
		out.Set.BlindSampleRate = &r
	}
	if doc.Rules != nil {
		out.HasRules = true
		out.Set.Rules = make([]rules.Definition, 0, len(*doc.Rules))
		for _, r := range *doc.Rules {
			out.Set.Rules = append(out.Set.Rules, rules.Definition{
				ID: r.ID, Kind: r.Kind, Pattern: r.Pattern, Enabled: r.Enabled != nil && *r.Enabled,
				CategoryCode: r.CategoryCode, Priority: r.Priority,
			})
		}
	}
	if doc.Categories != nil {
		out.HasCategories = true
		cats := append([]risk.Category{}, *doc.Categories...)
		// 向后兼容旧配置文件（ADR-0010）：若文件未显式写 inject 且存在非空 backfill，则兼容推导为 true。
		if rootObj, ok := generic.(map[string]any); ok {
			if rawCats, ok := rootObj["categories"].([]any); ok {
				for i := range cats {
					if i >= len(rawCats) {
						break
					}
					if catObj, ok := rawCats[i].(map[string]any); ok {
						if _, explicit := catObj["inject"]; !explicit && cats[i].Backfill != nil {
							cats[i].Inject = true
						}
					}
				}
			}
		}
		out.Set.Categories = cats
	}
	if doc.Profiles != nil {
		out.HasProfiles = true
		out.Set.Profiles = append([]risk.Profile{}, *doc.Profiles...)
	}
	return out, nil
}

// MarshalConfigFile 把配置集编码为导入文件格式（含三个节与可选全局注入模式，缩进 2 空格，以换行结尾，LF）。
func MarshalConfigFile(set ConfigSet) ([]byte, error) {
	version := ConfigSchemaVersion
	doc := FileDoc{SchemaVersion: &version}
	if set.InjectionMode != "" {
		mode := set.InjectionMode
		doc.InjectionMode = &mode
	}
	if set.BlindSampleRate != nil {
		r := *set.BlindSampleRate
		doc.BlindSampleRate = &r
	}
	rs := make([]FileRule, 0, len(set.Rules))
	for _, d := range set.Rules {
		enabled := d.Enabled
		rs = append(rs, FileRule{ID: d.ID, Kind: d.Kind, Pattern: d.Pattern, Enabled: &enabled, CategoryCode: d.CategoryCode, Priority: d.Priority})
	}
	cats := append([]risk.Category{}, set.Categories...)
	profs := append([]risk.Profile{}, set.Profiles...)
	doc.Rules, doc.Categories, doc.Profiles = &rs, &cats, &profs

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("编码配置失败：%w", err)
	}
	return buf.Bytes(), nil
}

// checkSchema 按目标类型 t 的 JSON 标签核对 v（通用解码的结果）：未知字段与缺少的必需键记入 problems。
// 键名按字节精确比较（encoding/json 默认大小写不敏感，这里不允许）。any 类型的字段视为叶子。
func checkSchema(v any, t reflect.Type, path string, problems *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return // 类型不符由严格解码报告
		}
		fields := jsonFields(t)
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ft, known := fields[k]
			if !known {
				msg := fmt.Sprintf("%s：未知字段（不允许）", joinPath(path, k))
				if looksSensitive(k) {
					msg += "；导入文件不得包含密钥、原始请求/响应文本或 OIDC 配置"
				}
				*problems = append(*problems, msg)
				continue
			}
			checkSchema(obj[k], ft, joinPath(path, k), problems)
		}
		for _, req := range requiredKeys[t] {
			if _, ok := obj[req]; !ok {
				*problems = append(*problems, fmt.Sprintf("%s：缺少必需字段，必须显式给出", joinPath(path, req)))
			}
		}
	case reflect.Slice:
		arr, ok := v.([]any)
		if !ok {
			return
		}
		for i, el := range arr {
			checkSchema(el, t.Elem(), fmt.Sprintf("%s[%d]", path, i+1), problems)
		}
	case reflect.Map:
		obj, ok := v.(map[string]any)
		if !ok {
			return
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			checkSchema(obj[k], t.Elem(), joinPath(path, k), problems)
		}
	}
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// jsonFields 返回结构体 t 的 JSON 键名到字段类型的映射。
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := make(map[string]reflect.Type, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = f.Type
	}
	return out
}

// scanDuplicateKeys 扫描任意层级的重复键。encoding/json 遇到重复键时静默取最后一个，
// 对配置文件来说这是难以察觉的误操作，因此一律拒绝。data 必须已确认是合法 JSON。
func scanDuplicateKeys(data []byte, problems *[]string) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func(path string)
	walk = func(path string) {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch d := tok.(type) {
		case json.Delim:
			switch d {
			case '{':
				seen := map[string]bool{}
				for dec.More() {
					kt, err := dec.Token()
					if err != nil {
						return
					}
					key, _ := kt.(string)
					p := joinPath(path, key)
					if seen[key] {
						*problems = append(*problems, fmt.Sprintf("%s：键重复（同一对象内出现多次）", p))
					}
					seen[key] = true
					walk(p)
				}
				_, _ = dec.Token() // '}'
			case '[':
				for i := 1; dec.More(); i++ {
					walk(fmt.Sprintf("%s[%d]", path, i))
				}
				_, _ = dec.Token() // ']'
			}
		}
	}
	walk("")
}
