// Package rules 实现规则定义、候选规则集的构建与校验，以及白名单、关键词、RE2 正则匹配。
//
// 匹配器构建后不可变，可被任意多个 goroutine 并发使用。
package rules

import (
	"cmp"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"sort"
	"strings"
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
	id          string
	kind        Kind
	pattern     string // 原始配置词/正则（用于审计展示，不含请求原文）
	literal     string // 已折叠的字面量（keyword、allow）
	re          *regexp.Regexp
	reqLits     []string // 仅 Build 期间临时持有正则必含字面量，入自动机后清空
	prefiltered bool
	regexSlot   int
	category    string
	priority    int
}

const (
	acTargetAllow uint8 = iota + 1
	acTargetKeyword
	acTargetRegex
)

type acTarget struct {
	kind uint8
	idx  int
}

// Matcher 是不可变的规则匹配器。
type Matcher struct {
	detector            []compiledRule // keyword 与 regex，已按优先级降序、ID 升序排列
	regexIndices        []int          // detector 中正则规则的下标，保持既有优先级顺序
	numRegexSlots       int
	allRegexPrefiltered bool
	ac                  *acAutomaton
	patTargets          [][]acTarget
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
				c.literal, _, _ = fold(d.Pattern)
			case KindRegex:
				re, err := regexp.Compile(d.Pattern)
				switch {
				case err != nil:
					ruleErrs = append(ruleErrs, "正则无法按 RE2 语法编译："+err.Error())
				case re.MatchString(""):
					ruleErrs = append(ruleErrs, "正则可以匹配空串，会对任何文本命中")
				default:
					c.re = re
					if syn, serr := syntax.Parse(d.Pattern, syntax.Perl); serr == nil {
						c.reqLits = regexRequiredLiterals(syn)
					}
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

	m := &Matcher{allRegexPrefiltered: true}
	var allows []compiledRule
	for _, c := range compiled {
		if c.kind == KindAllow {
			allows = append(allows, c)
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

	var patterns []string
	var targets [][]acTarget
	patMap := make(map[string]int, len(allows)+len(m.detector))
	addPattern := func(pat string, tgt acTarget) {
		if pat == "" {
			return
		}
		pid, ok := patMap[pat]
		if !ok {
			pid = len(patterns)
			patMap[pat] = pid
			patterns = append(patterns, pat)
			targets = append(targets, nil)
		}
		targets[pid] = append(targets[pid], tgt)
	}

	for _, a := range allows {
		addPattern(a.literal, acTarget{kind: acTargetAllow})
	}
	for i := range m.detector {
		c := &m.detector[i]
		switch c.kind {
		case KindKeyword:
			addPattern(c.literal, acTarget{kind: acTargetKeyword, idx: i})
		case KindRegex:
			m.regexIndices = append(m.regexIndices, i)
			if len(c.reqLits) > 0 {
				c.prefiltered = true
				c.regexSlot = m.numRegexSlots
				m.numRegexSlots++
				for _, lit := range c.reqLits {
					addPattern(lit, acTarget{kind: acTargetRegex, idx: c.regexSlot})
				}
				c.reqLits = nil
			} else {
				m.allRegexPrefiltered = false
			}
		}
	}
	ac, err := newACAutomaton(patterns)
	if err != nil {
		return nil, []BuildError{{Message: err.Error()}}
	}
	m.ac = ac
	m.patTargets = targets
	return m, nil
}

// interval 是原文上的字节区间 [start, end)。
type interval struct{ start, end int }

type kwCandidate struct {
	idx   int
	start int
	end   int
}

type detectorHit struct {
	idx  int
	span interval
}

// Match 在 text 上执行白名单豁免、关键词与正则匹配。
//
// 只有"存在至少一处未被某个白名单区间完全覆盖的命中"，该规则才算命中。
// 命中白名单本身不代表整体放行。
func (m *Matcher) Match(text string) Result {
	if len(m.detector) == 0 || text == "" {
		return Result{}
	}
	folded, omap, validUTF8 := fold(text)

	var allowIvs []interval
	var kwBuf [16]kwCandidate
	kwCands := kwBuf[:0]

	var regexMask uint64
	var regexMaskLarge []bool
	anyLargeRegex := false

	// 直接内联 DFA 遍历，避免回调函数捕获局部变量引起堆逃逸分配。
	if m.ac != nil && folded != "" {
		ac := m.ac
		trans := ac.trans
		classes := &ac.classes
		outputs := ac.outputs
		patLens := ac.patLens
		stride := ac.stride
		patTargets := m.patTargets

		var state uint32
		for i := 0; i < len(folded); i++ {
			raw := trans[state+uint32(classes[folded[i]])]
			if raw&acMatchFlag == 0 {
				state = raw
				continue
			}
			state = raw & acMatchMask
			nodeIdx := state / stride
			end := i + 1
			for _, pid := range outputs[nodeIdx] {
				start := end - patLens[pid]
				for _, t := range patTargets[pid] {
					switch t.kind {
					case acTargetAllow:
						allowIvs = append(allowIvs, interval{toOrig(omap, start), toOrig(omap, end)})
					case acTargetKeyword:
						kwCands = append(kwCands, kwCandidate{idx: t.idx, start: start, end: end})
					case acTargetRegex:
						if m.numRegexSlots <= 64 {
							regexMask |= uint64(1) << t.idx
						} else {
							if regexMaskLarge == nil {
								regexMaskLarge = make([]bool, m.numRegexSlots)
							}
							regexMaskLarge[t.idx] = true
							anyLargeRegex = true
						}
					}
				}
			}
		}
	}

	hasCandidateRegex := len(m.regexIndices) > 0 && (!validUTF8 || !m.allRegexPrefiltered || regexMask != 0 || anyLargeRegex)
	if len(kwCands) == 0 && !hasCandidateRegex {
		return Result{}
	}

	var ex exemptions
	if len(allowIvs) > 0 {
		ex = buildExemptions(allowIvs)
	}

	var kwResBuf [8]detectorHit
	kwRes := kwResBuf[:0]
	if len(kwCands) > 0 {
		if len(kwCands) > 1 {
			slices.SortFunc(kwCands, func(a, b kwCandidate) int {
				if c := cmp.Compare(a.idx, b.idx); c != 0 {
					return c
				}
				return cmp.Compare(a.end, b.end)
			})
		}
		matchedIdx := -1
		for _, c := range kwCands {
			if c.idx == matchedIdx {
				continue
			}
			iv := interval{toOrig(omap, c.start), toOrig(omap, c.end)}
			if len(ex.starts) == 0 || !ex.covers(iv.start, iv.end) {
				kwRes = append(kwRes, detectorHit{idx: c.idx, span: iv})
				matchedIdx = c.idx
			}
		}
	}

	var reResBuf [8]detectorHit
	reRes := reResBuf[:0]
	if hasCandidateRegex {
		for _, detIdx := range m.regexIndices {
			r := &m.detector[detIdx]
			if validUTF8 && r.prefiltered {
				if m.numRegexSlots <= 64 {
					if regexMask&(uint64(1)<<r.regexSlot) == 0 {
						continue
					}
				} else if !anyLargeRegex || !regexMaskLarge[r.regexSlot] {
					continue
				}
			}
			if span, ok := firstUnexemptedRegex(r.re, text, ex); ok {
				reRes = append(reRes, detectorHit{idx: detIdx, span: span})
			}
		}
	}

	if len(kwRes) == 0 && len(reRes) == 0 {
		return Result{}
	}

	total := len(kwRes) + len(reRes)
	res := Result{
		Hit:          true,
		RuleIDs:      make([]string, 0, total),
		RulePatterns: make([]string, 0, total),
		Matches:      make([]MatchSpan, 0, total),
	}
	var seenCat map[string]struct{}
	appendHit := func(h detectorHit) {
		r := &m.detector[h.idx]
		res.RuleIDs = append(res.RuleIDs, r.id)
		res.RulePatterns = append(res.RulePatterns, r.pattern)
		res.Matches = append(res.Matches, MatchSpan{RuleID: r.id, Start: h.span.start, End: h.span.end})
		if r.category != "" {
			if seenCat == nil {
				seenCat = make(map[string]struct{}, total)
			}
			if _, dup := seenCat[r.category]; !dup {
				seenCat[r.category] = struct{}{}
				res.CategoryCodes = append(res.CategoryCodes, r.category)
			}
		}
	}

	// 双指针归并两个均按 detectorIdx 升序排列的切片，保持优先级降序、ID 升序的既定输出顺序。
	ki, ri := 0, 0
	for ki < len(kwRes) && ri < len(reRes) {
		if kwRes[ki].idx < reRes[ri].idx {
			appendHit(kwRes[ki])
			ki++
		} else {
			appendHit(reRes[ri])
			ri++
		}
	}
	for ; ki < len(kwRes); ki++ {
		appendHit(kwRes[ki])
	}
	for ; ri < len(reRes); ri++ {
		appendHit(reRes[ri])
	}
	return res
}

// exemptions 收集白名单在原文上的全部区间，用于判断覆盖。
type exemptions struct {
	starts    []int // 升序
	prefixMax []int // 对应 starts 前缀中的最大 end
}

// buildExemptions 按起点升序构造白名单覆盖索引。
func buildExemptions(ivs []interval) exemptions {
	slices.SortFunc(ivs, func(a, b interval) int { return cmp.Compare(a.start, b.start) })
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
	if len(e.starts) == 0 {
		return false
	}
	// 起点不晚于 start 的区间数量。
	n := sort.Search(len(e.starts), func(i int) bool { return e.starts[i] > start })
	if n == 0 {
		return false
	}
	return e.prefixMax[n-1] >= end
}

// firstUnexemptedRegex 返回正则在 text 上的首个未被白名单区间完整覆盖的匹配区间。
func firstUnexemptedRegex(re *regexp.Regexp, text string, ex exemptions) (interval, bool) {
	if len(ex.starts) == 0 {
		loc := re.FindStringIndex(text)
		if loc == nil {
			return interval{}, false
		}
		return interval{loc[0], loc[1]}, true
	}
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if !ex.covers(loc[0], loc[1]) {
			return interval{loc[0], loc[1]}, true
		}
	}
	return interval{}, false
}

// toOrig 将折叠后文本的字节偏移还原为原文的字节偏移。
func toOrig(omap []int32, i int) int {
	if omap == nil {
		return i
	}
	return int(omap[i])
}
