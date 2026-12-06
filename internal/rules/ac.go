package rules

import (
	"fmt"
	"math"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// acMatchFlag 打包在 DFA 转移表项的最高位：目标状态存在输出时置位，
	// 从而将常规无命中字节扫描收敛为一次位测试分支。
	acMatchFlag uint32 = 1 << 31
	acMatchMask uint32 = acMatchFlag - 1
)

// acAutomaton 是基于字节等价类压缩与预乘状态编号的只读 Aho-Corasick DFA。
// 构建后并发安全，可直接索引 Go string，零字符串拷贝、零每次扫描堆分配。
type acAutomaton struct {
	patLens []int
	classes [256]uint8
	stride  uint32
	trans   []uint32
	outputs [][]uint32
}

type acEdge struct {
	b    byte
	next uint32
}

type acBuildNode struct {
	children []acEdge
	fail     uint32
	out      []uint32
}

func (n *acBuildNode) findChild(b byte) (uint32, bool) {
	for _, e := range n.children {
		if e.b == b {
			return e.next, true
		}
	}
	return 0, false
}

// newACAutomaton 根据非空去重字面量模式构造预乘 DFA。空集合返回 nil, nil。
func newACAutomaton(patterns []string) (*acAutomaton, error) {
	if len(patterns) == 0 {
		return nil, nil
	}

	nodes := make([]acBuildNode, 1, 64)
	var rootChildren [256]uint32 // 根结点常用字节直查，避免建树期线性搜索根节点边表
	var used [256]bool

	patLens := make([]int, len(patterns))

	for patID, p := range patterns {
		if p == "" {
			continue
		}
		patLens[patID] = len(p)

		cur := uint32(0)
		for i := 0; i < len(p); i++ {
			b := p[i]
			used[b] = true
			if cur == 0 {
				if next := rootChildren[b]; next != 0 {
					cur = next
					continue
				}
				next := uint32(len(nodes))
				nodes = append(nodes, acBuildNode{})
				rootChildren[b] = next
				nodes[0].children = append(nodes[0].children, acEdge{b: b, next: next})
				cur = next
				continue
			}
			if next, ok := nodes[cur].findChild(b); ok {
				cur = next
				continue
			}
			next := uint32(len(nodes))
			nodes = append(nodes, acBuildNode{})
			nodes[cur].children = append(nodes[cur].children, acEdge{b: b, next: next})
			cur = next
		}
		nodes[cur].out = append(nodes[cur].out, uint32(patID))
	}

	if len(nodes) == 1 {
		return nil, nil
	}

	// 计算字节等价类：未在任何模式中出现的字节共用类 0，在根节点总是回到状态 0。
	var classes [256]uint8
	usedCount := 0
	for b := 0; b < 256; b++ {
		if used[b] {
			usedCount++
		}
	}
	var stride uint32
	if usedCount == 256 {
		stride = 256
		for b := 0; b < 256; b++ {
			classes[b] = uint8(b)
		}
	} else {
		// nextClass 使用 uint32，确保即使 usedCount == 255 时也不会发生 uint8 溢出。
		var nextClass uint32 = 1
		for b := 0; b < 256; b++ {
			if used[b] {
				classes[b] = uint8(nextClass)
				nextClass++
			}
		}
		stride = nextClass
	}

	if uint64(len(nodes)) > uint64(math.MaxUint32) || uint64(len(nodes))*uint64(stride) > uint64(acMatchMask) {
		return nil, fmt.Errorf("Aho-Corasick 状态表规模（%d * %d）超过上限 %d", len(nodes), stride, acMatchMask)
	}

	// BFS 建立 fail 链、合并字典输出并填满预乘 DFA 转移表。
	numStates := uint32(len(nodes))
	trans := make([]uint32, int(numStates)*int(stride))
	outputs := make([][]uint32, numStates)

	queue := make([]uint32, 0, numStates)
	for _, e := range nodes[0].children {
		nodes[e.next].fail = 0
		trans[int(classes[e.b])] = e.next * stride
		queue = append(queue, e.next)
	}

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		fail := nodes[cur].fail

		// 合并 fail 链输出；BFS 顺序保证 nodes[fail].out 已包含其整条链。
		curOut := nodes[cur].out
		failOut := nodes[fail].out
		if len(failOut) > 0 {
			merged := make([]uint32, len(curOut)+len(failOut))
			copy(merged, curOut)
			copy(merged[len(curOut):], failOut)
			nodes[cur].out = merged
			outputs[cur] = merged
		} else if len(curOut) > 0 {
			outputs[cur] = curOut
		}

		// 先整体继承 fail 状态在当前字面表下的 DFA 行，再覆盖当前状态的显式出边。
		curBase := int(cur) * int(stride)
		failBase := int(fail) * int(stride)
		copy(trans[curBase:curBase+int(stride)], trans[failBase:failBase+int(stride)])

		for _, e := range nodes[cur].children {
			cls := int(classes[e.b])
			nextFail := trans[failBase+cls] / stride
			nodes[e.next].fail = nextFail
			trans[curBase+cls] = e.next * stride
			queue = append(queue, e.next)
		}
	}

	// 将“目标状态含命中输出”的标志打入转移值高位，减少热循环判断。
	for i, dest := range trans {
		destNode := dest / stride
		if len(outputs[destNode]) > 0 {
			trans[i] = dest | acMatchFlag
		}
	}

	return &acAutomaton{
		patLens: patLens,
		classes: classes,
		stride:  stride,
		trans:   trans,
		outputs: outputs,
	}, nil
}

// scan 在 text 上执行单遍字节流扫描，按命中结束位置升序回调每个重叠匹配的 (patID, start, end)。
func (a *acAutomaton) scan(text string, fn func(patID, start, end int)) {
	if a == nil || text == "" {
		return
	}
	trans := a.trans
	classes := &a.classes
	outputs := a.outputs
	patLens := a.patLens
	stride := a.stride

	var state uint32
	for i := 0; i < len(text); i++ {
		raw := trans[state+uint32(classes[text[i]])]
		if raw&acMatchFlag == 0 {
			state = raw
			continue
		}
		state = raw & acMatchMask
		nodeIdx := state / stride
		end := i + 1
		for _, patID := range outputs[nodeIdx] {
			fn(int(patID), end-patLens[patID], end)
		}
	}
}

// foldRune 与 fold 函数保持完全一致的单字符规范化映射。
func foldRune(r rune) rune {
	return unicode.ToLower(unicode.ToUpper(r))
}

// regexRequiredLiterals 从 RE2 语法树中抽取“任一匹配都必须包含的折叠后字面量集合”（空或不确定时返回 nil）。
// 当返回非空切片 lits 时，保证对于任意合法 UTF-8 串 s：re.MatchString(s) ⇒ fold(s) 至少包含 lits 中之一。
//
// 这里的规则偏保守：存在可选分支、任意未受限字符或未知等价折叠风险时直接返回 nil，安全回退到常规正则执行。
func regexRequiredLiterals(re *syntax.Regexp) []string {
	if re == nil {
		return nil
	}
	switch re.Op {
	case syntax.OpCapture:
		if len(re.Sub) == 1 {
			return regexRequiredLiterals(re.Sub[0])
		}
		return nil

	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil
		}
		if re.Flags&syntax.FoldCase != 0 {
			for _, r := range re.Rune {
				want := foldRune(r)
				// 核实 SimpleFold 等价类内每个字符都折叠到同一规范 rune，防止少数冷僻字符出现偏差。
				for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
					if foldRune(f) != want {
						return nil
					}
				}
			}
		}
		lit, _, valid := fold(string(re.Rune))
		if !valid || lit == "" {
			return nil
		}
		return []string{lit}

	case syntax.OpPlus:
		if len(re.Sub) == 1 {
			return regexRequiredLiterals(re.Sub[0])
		}
		return nil

	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return regexRequiredLiterals(re.Sub[0])
		}
		return nil

	case syntax.OpConcat:
		var best []string
		bestScore := -1
		for _, sub := range re.Sub {
			cands := regexRequiredLiterals(sub)
			if len(cands) == 0 {
				continue
			}
			minLen := len(cands[0])
			for _, s := range cands[1:] {
				if len(s) < minLen {
					minLen = len(s)
				}
			}
			// 优先选择最短字面量更长且候选分支更少的组合，以提高预过滤淘汰率。
			score := minLen*100 - len(cands)
			if score > bestScore {
				bestScore = score
				best = cands
			}
		}
		return best

	case syntax.OpAlternate:
		const maxAltLits = 16
		seen := make(map[string]struct{})
		var merged []string
		for _, sub := range re.Sub {
			branch := regexRequiredLiterals(sub)
			if len(branch) == 0 {
				return nil
			}
			for _, lit := range branch {
				if _, ok := seen[lit]; !ok {
					seen[lit] = struct{}{}
					merged = append(merged, lit)
					if len(merged) > maxAltLits {
						return nil
					}
				}
			}
		}
		return merged

	default:
		return nil
	}
}

// fold 做 Unicode 简单大小写折叠。返回：
//   - folded：折叠后的字符串（无需任何变换时直接复用原串 s）；
//   - omap：折叠后字节位置到原文字节位置的映射（所有字符字节长度未变化时为 nil，表示 1:1 一致）；
//   - validUTF8：输入是否未出现孤立非法 UTF-8 字节。
func fold(s string) (folded string, omap []int32, validUTF8 bool) {
	validUTF8 = true
	if s == "" {
		return "", nil, true
	}

	var sb strings.Builder
	started := false
	lenChanged := false

	initBuilder := func(upto int) {
		sb.Grow(len(s))
		sb.WriteString(s[:upto])
		started = true
	}

	initOmap := func(foldedPrefixLen int) {
		omap = make([]int32, foldedPrefixLen, len(s)+1)
		// 此前折叠后长度与原长度始终一致（1:1），直接顺序填充即可。
		for k := 0; k < foldedPrefixLen; k++ {
			omap[k] = int32(k)
		}
		lenChanged = true
	}

	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 'A' && b <= 'Z' {
				if !started {
					initBuilder(i)
				}
				sb.WriteByte(b + ('a' - 'A'))
				if lenChanged {
					omap = append(omap, int32(i))
				}
			} else {
				if started {
					sb.WriteByte(b)
				}
				if lenChanged {
					omap = append(omap, int32(i))
				}
			}
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			validUTF8 = false
			if started {
				sb.WriteByte(b)
			}
			if lenChanged {
				omap = append(omap, int32(i))
			}
			i++
			continue
		}

		f := foldRune(r)
		if f == r {
			if started {
				sb.WriteString(s[i : i+size])
			}
			if lenChanged {
				for k := 0; k < size; k++ {
					omap = append(omap, int32(i))
				}
			}
			i += size
			continue
		}

		if !started {
			initBuilder(i)
		}
		before := sb.Len()
		sb.WriteRune(f)
		written := sb.Len() - before
		if !lenChanged && written != size {
			initOmap(before)
		}
		if lenChanged {
			for k := 0; k < written; k++ {
				omap = append(omap, int32(i))
			}
		}
		i += size
	}

	if !started {
		return s, nil, validUTF8
	}
	if lenChanged {
		omap = append(omap, int32(len(s)))
	}
	return sb.String(), omap, validUTF8
}
