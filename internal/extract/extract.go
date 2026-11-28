// Package extract 从已解码的 JSON 树中抽取待审计文本。
//
// 抽取器与协议无关：协议插件通过 Options.SkipKeys 声明需要跳过的元数据键。
// 输出具有确定性（对象键按字典序遍历），并限制递归深度与总字节数。
package extract

import (
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultMaxDepth 是规格规定的默认最大递归深度。
	DefaultMaxDepth = 16
	// DefaultMaxBytes 是规格规定的默认最大扫描字节数（64 KiB）。
	DefaultMaxBytes = 64 * 1024

	separator = "\n"
)

// Options 控制抽取行为。零值字段使用规格默认值。
type Options struct {
	// MaxDepth 是最大递归深度：根值深度为 0，深度大于 MaxDepth 的值不再抽取。
	MaxDepth int
	// MaxBytes 是输出文本（含片段间分隔符）的最大字节数。
	MaxBytes int
	// SkipKeys 中的对象键，其整个值子树被忽略。
	SkipKeys map[string]struct{}
}

// Result 是抽取结果。
type Result struct {
	// Text 是抽取出的文本，片段以换行分隔，始终为合法 UTF-8。
	Text string
	// ScannedBytes 是已纳入扫描的文本字节数。规格的"最大扫描字节数"按输出文本（含片段间
	// 分隔符）计量，因此它恒等于 len(Text)，并不是输入的总大小；超出部分见 ByteTruncated。
	ScannedBytes int
	// DepthTruncated 表示存在因超过最大深度而被忽略的内容。
	DepthTruncated bool
	// ByteTruncated 表示存在因超过字节上限而未被抽取的内容。
	ByteTruncated bool
}

// Extract 递归抽取 node 中的字符串值。只处理 string、[]any 与 map[string]any，
// 数字、布尔、null 和对象键名均不抽取。
//
// 截断标志（DepthTruncated、ByteTruncated）表示存在未扫描的内容，调用方不得据此短路放行。
func Extract(node any, opts Options) Result {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = DefaultMaxDepth
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}

	w := walker{opts: opts}
	w.walk(node, 0)

	text := w.buf.String()
	return Result{
		Text:           text,
		ScannedBytes:   len(text),
		DepthTruncated: w.depthTruncated,
		ByteTruncated:  w.byteTruncated,
	}
}

type walker struct {
	opts           Options
	buf            strings.Builder
	depthTruncated bool
	byteTruncated  bool
}

// walk 返回 false 表示已达到字节上限，应停止继续扫描。
func (w *walker) walk(node any, depth int) bool {
	switch v := node.(type) {
	case string:
		if v == "" {
			return true
		}
		if depth > w.opts.MaxDepth {
			w.depthTruncated = true
			return true
		}
		return w.append(v)
	case []any:
		if len(v) == 0 {
			return true
		}
		if depth > w.opts.MaxDepth {
			w.depthTruncated = true
			return true
		}
		for _, item := range v {
			if !w.walk(item, depth+1) {
				return false
			}
		}
	case map[string]any:
		if len(v) == 0 {
			return true
		}
		if depth > w.opts.MaxDepth {
			w.depthTruncated = true
			return true
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			if _, skip := w.opts.SkipKeys[k]; skip {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !w.walk(v[k], depth+1) {
				return false
			}
		}
	}
	return true
}

// append 追加一个非空片段；放不下时在 UTF-8 字符边界截断并置位 ByteTruncated。
func (w *walker) append(s string) bool {
	sep := ""
	if w.buf.Len() > 0 {
		sep = separator
	}
	remaining := w.opts.MaxBytes - w.buf.Len()

	if len(sep)+len(s) <= remaining {
		w.buf.WriteString(sep)
		w.buf.WriteString(s)
		return true
	}

	w.byteTruncated = true
	if avail := remaining - len(sep); avail > 0 {
		if cut := runeBoundary(s, avail); cut > 0 {
			w.buf.WriteString(sep)
			w.buf.WriteString(s[:cut])
		}
	}
	return false
}

// runeBoundary 返回不超过 limit 的最大字符边界。
func runeBoundary(s string, limit int) int {
	if limit >= len(s) {
		return len(s)
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return limit
}
