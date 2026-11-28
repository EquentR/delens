// Package snapshot 提供不可变的配置快照及其原子持有者。
//
// 第一阶段中快照只包含规则匹配器；TASK-13 会把自定义分类索引加入同一快照，
// 使规则与分类作为一个整体原子替换（届时同时放宽 archtest 中 snapshot 对 risk 的依赖）。
package snapshot

import (
	"sync/atomic"
	"time"

	"github.com/EquentR/delens/internal/rules"
)

// Snapshot 是某一时刻生效的不可变配置集合。
type Snapshot struct {
	// Version 是快照版本，由调用方（例如数据库中的配置修订号）提供。
	Version int64
	// BuiltAt 是构建时间。
	BuiltAt time.Time
	// rules 是规则匹配器。保持未导出，使下游（router、gateway）只通过 Snapshot 的方法
	// 访问规则，从而无需 import rules 包（5.4 节包依赖方向）。
	rules *rules.Matcher
}

// MatchResult 是一次规则匹配的结果。它是 rules.Result 的别名，使调用方可以只依赖本包。
type MatchResult = rules.Result

// Match 在文本上执行规则匹配。结果不含原文片段。
func (s *Snapshot) Match(text string) MatchResult {
	return s.rules.Match(text)
}

// Holder 以原子指针持有当前快照。零值可用，初始没有可用快照。
type Holder struct {
	p atomic.Pointer[Snapshot]
}

// Load 返回当前快照；尚无可用快照时返回 nil。取得的快照在后续替换后仍可安全使用。
func (h *Holder) Load() *Snapshot {
	return h.p.Load()
}

// Ready 表示是否已经有可用快照。
func (h *Holder) Ready() bool {
	return h.p.Load() != nil
}

// TryReplace 用 defs 构建候选快照，仅当构建与校验全部通过时才原子替换当前快照。
// 失败时返回全部错误，当前快照保持不变。
func (h *Holder) TryReplace(version int64, defs []rules.Definition) []rules.BuildError {
	matcher, errs := rules.Build(defs)
	if len(errs) > 0 {
		return errs
	}
	h.p.Store(&Snapshot{Version: version, BuiltAt: time.Now(), rules: matcher})
	return nil
}
