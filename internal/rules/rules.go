// Package rules 实现规则定义、候选规则集的构建与校验，以及白名单、关键词、RE2 正则匹配。
//
// 匹配器构建后不可变，可被任意多个 goroutine 并发使用。
package rules

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind 是规则种类。
type Kind string

const (
	// KindAllow 是白名单：字面短语，用于豁免被它完全覆盖的关键词/正则命中。
	KindAllow Kind = "allow"
	// KindKeyword 是关键词：字面短语，做 Unicode 简单大小写折叠后匹配。
	KindKeyword Kind = "keyword"
	// KindRegex 是 RE2 正则：在原文上匹配，区分大小写，需要时使用内联标志 (?i)。
	KindRegex Kind = "regex"
)

// MaxPatternBytes 是单条规则模式的最大字节数。
const MaxPatternBytes = 1024

// Definition 是一条规则的定义。
type Definition struct {
	ID           string `json:"id"`
	Kind         Kind   `json:"kind"`
	Pattern      string `json:"pattern"`
	Enabled      bool   `json:"enabled"`
	CategoryCode string `json:"category_code"` // 可选：命中时关联的自定义分类 code
	Priority     int    `json:"priority"`      // 数值越大越优先
}

// BuildError 描述一条规则的校验失败。RuleID 可能为空（规则缺少 ID）。
type BuildError struct {
	RuleID  string
	Message string
}

func (e BuildError) Error() string {
	if e.RuleID == "" {
		return "规则 id 缺失或无效：" + e.Message
	}
	return fmt.Sprintf("规则 %q：%s", e.RuleID, e.Message)
}

// MatchSpan 记录一条规则的首个未被豁免的命中位置。偏移为原文的字节偏移 [Start, End)，
// 不包含命中的文本内容。
type MatchSpan struct {
	RuleID string
	Start  int
	End    int
}

// Result 是一次匹配的结果，不含原文片段。
type Result struct {
	Hit bool
	// RuleIDs 按优先级降序、ID 升序排列。
	RuleIDs []string
	// RulePatterns 与 RuleIDs 顺序一致，记录命中规则配置的具体词/正则（来自管理员配置，不含请求原文）。
	RulePatterns []string
	// CategoryCodes 是命中规则关联的分类，按 RuleIDs 顺序去重。
	CategoryCodes []string
	// Matches 与 RuleIDs 顺序一致。
	Matches []MatchSpan
}

type compiledRule struct {
	id       string
	kind     Kind
	pattern  string // 原始配置词/正则（用于审计展示，不含请求原文）
	literal  string // 已折叠的字面量（keyword、allow）
	re       *regexp.Regexp
	category string
	priority int
}

// Matcher 是不可变的规则匹配器。
type Matcher struct {
	allows   []compiledRule
	detector []compiledRule // keyword 与 regex，已按优先级排序
}

// Build 校验并编译规则集。任一规则非法（包括被禁用的规则）时返回 nil 与全部错误，
// 不产生部分可用的匹配器。
func Build(defs []Definition) (*Matcher, []BuildError) {
	var errs []BuildError
	seen := make(map[string]struct{}, len(defs))
	var compiled []compiledRule

	for _, d := range defs {
		var ruleErrs []string
		if strings.TrimSpace(d.ID) == "" {
			ruleErrs = append(ruleErrs, "id 不能为空")
		} else if _, dup := seen[d.ID]; dup {
			ruleErrs = append(ruleErrs, "id 重复")
		}
		seen[d.ID] = struct{}{}

		c := compiledRule{id: d.ID, kind: d.Kind, pattern: d.Pattern, category: d.CategoryCode, priority: d.Priority}
		switch d.Kind {
		case KindAllow, KindKeyword, KindRegex:
		default:
			ruleErrs = append(ruleErrs, fmt.Sprintf("规则种类 %q 非法", d.Kind))
		}
		if strings.TrimSpace(d.Pattern) == "" {
			ruleErrs = append(ruleErrs, "模式不能为空")
		} else if len(d.Pattern) > MaxPatternBytes {
			ruleErrs = append(ruleErrs, fmt.Sprintf("模式长度 %d 字节超过上限 %d", len(d.Pattern), MaxPatternBytes))
		} else if !utf8.ValidString(d.Pattern) {
			ruleErrs = append(ruleErrs, "模式不是合法的 UTF-8")
		} else {
			switch d.Kind {
			case KindAllow, KindKeyword:
				c.literal, _ = fold(d.Pattern)
			case KindRegex:
				re, err := regexp.Compile(d.Pattern)
				switch {
				case err != nil:
					ruleErrs = append(ruleErrs, "正则无法按 RE2 语法编译："+err.Error())
				case re.MatchString(""):
					ruleErrs = append(ruleErrs, "正则可以匹配空串，会对任何文本命中")
				default:
					c.re = re
				}
			}
		}

		for _, msg := range ruleErrs {
			errs = append(errs, BuildError{RuleID: d.ID, Message: msg})
		}
		if len(ruleErrs) == 0 && d.Enabled {
			compiled = append(compiled, c)
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}

	m := &Matcher{}
	for _, c := range compiled {
		if c.kind == KindAllow {
			m.allows = append(m.allows, c)
		} else {
			m.detector = append(m.detector, c)
		}
	}
	sort.SliceStable(m.detector, func(i, j int) bool {
		a, b := m.detector[i], m.detector[j]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		return a.id < b.id
	})
	return m, nil
}

// interval 是原文上的字节区间 [start, end)。
type interval struct{ start, end int }

// Match 在 text 上执行白名单豁免、关键词与正则匹配。
//
// 只有"存在至少一处未被某个白名单区间完全覆盖的命中"，该规则才算命中。
// 命中白名单本身不代表整体放行。
func (m *Matcher) Match(text string) Result {
	if len(m.detector) == 0 || text == "" {
		return Result{}
	}
	folded, omap := fold(text)

	exempt := m.exemptions(folded, omap)

	var res Result
	seenCat := map[string]struct{}{}
	for _, r := range m.detector {
		span, ok := r.firstUnexempted(text, folded, omap, exempt)
		if !ok {
			continue
		}
		res.Hit = true
		res.RuleIDs = append(res.RuleIDs, r.id)
		res.RulePatterns = append(res.RulePatterns, r.pattern)
		res.Matches = append(res.Matches, MatchSpan{RuleID: r.id, Start: span.start, End: span.end})
		if r.category != "" {
			if _, dup := seenCat[r.category]; !dup {
				seenCat[r.category] = struct{}{}
				res.CategoryCodes = append(res.CategoryCodes, r.category)
			}
		}
	}
	return res
}

// exemptions 收集白名单在原文上的全部区间，用于判断覆盖。
type exemptions struct {
	starts    []int // 升序
	prefixMax []int // 对应 starts 前缀中的最大 end
}

func (m *Matcher) exemptions(folded string, omap []int32) exemptions {
	var ivs []interval
	for _, a := range m.allows {
		for _, loc := range literalOccurrences(folded, a.literal) {
			ivs = append(ivs, interval{toOrig(omap, loc[0]), toOrig(omap, loc[1])})
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].start < ivs[j].start })
	e := exemptions{starts: make([]int, len(ivs)), prefixMax: make([]int, len(ivs))}
	maxEnd := -1
	for i, iv := range ivs {
		if iv.end > maxEnd {
			maxEnd = iv.end
		}
		e.starts[i] = iv.start
		e.prefixMax[i] = maxEnd
	}
	return e
}

// covers 判断是否存在单个白名单区间完全覆盖 [start, end)。
func (e exemptions) covers(start, end int) bool {
	// 起点不晚于 start 的区间数量。
	n := sort.Search(len(e.starts), func(i int) bool { return e.starts[i] > start })
	if n == 0 {
		return false
	}
	return e.prefixMax[n-1] >= end
}

func (r compiledRule) firstUnexempted(text, folded string, omap []int32, ex exemptions) (interval, bool) {
	switch r.kind {
	case KindKeyword:
		for _, loc := range literalOccurrences(folded, r.literal) {
			iv := interval{toOrig(omap, loc[0]), toOrig(omap, loc[1])}
			if !ex.covers(iv.start, iv.end) {
				return iv, true
			}
		}
	case KindRegex:
		for _, loc := range r.re.FindAllStringIndex(text, -1) {
			if !ex.covers(loc[0], loc[1]) {
				return interval{loc[0], loc[1]}, true
			}
		}
	}
	return interval{}, false
}

// literalOccurrences 返回 lit 在 s 中的全部出现位置（允许重叠）。
func literalOccurrences(s, lit string) [][2]int {
	var out [][2]int
	from := 0
	for from <= len(s)-len(lit) {
		i := strings.Index(s[from:], lit)
		if i < 0 {
			break
		}
		start := from + i
		out = append(out, [2]int{start, start + len(lit)})
		_, size := utf8.DecodeRuneInString(s[start:])
		from = start + size
	}
	return out
}

func toOrig(omap []int32, i int) int {
	if omap == nil {
		return i
	}
	return int(omap[i])
}

// fold 做 Unicode 简单大小写折叠。返回折叠后的文本，以及折叠后字节偏移到原文字节偏移的
// 映射；当折叠没有改变任何字符的字节长度时映射为 nil（偏移一致）。
func fold(s string) (string, []int32) {
	// 快速路径：纯 ASCII 折叠不改变长度。
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(s), nil
	}

	var sb strings.Builder
	sb.Grow(len(s))
	omap := make([]int32, 0, len(s)+1)
	changed := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// 非法字节原样保留。
			sb.WriteByte(s[i])
			omap = append(omap, int32(i))
			i++
			continue
		}
		f := unicode.ToLower(unicode.ToUpper(r))
		before := sb.Len()
		sb.WriteRune(f)
		if sb.Len()-before != size {
			changed = true
		}
		for j := before; j < sb.Len(); j++ {
			omap = append(omap, int32(i))
		}
		i += size
	}
	omap = append(omap, int32(len(s)))
	if !changed {
		return sb.String(), nil
	}
	return sb.String(), omap
}
