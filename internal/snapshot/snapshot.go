// Package snapshot 提供不可变的配置快照及其原子持有者。
//
// 快照把规则匹配器、自定义分类索引（risk.Index）与问题档案集（risk.ProfileSet）作为一个整体构建、
// 整体替换：任何一方构建失败都不会替换当前快照（G5），不会出现半新半旧的状态。
// 下游（router、gateway）只通过 Snapshot 的方法访问这些内容，从而无需 import rules（5.4 节包依赖方向）。
package snapshot

import (
	"sync/atomic"
	"time"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
)

// Input 是构建一个候选快照所需的全部配置定义。
type Input struct {
	Rules      []rules.Definition
	Categories []risk.Category
	Profiles   []risk.Profile
}

// Result 是一次 TryReplace 的结果。
//
// 规则非法使整个候选构建失败（RuleErrors 非空，快照未替换）；非法的分类与问题档案则只被排除、
// 不影响其余内容（规格 §4.1），被排除项及全部问题列在 Categories 与 Profiles 中，供调用方告警。
type Result struct {
	// RuleErrors 非空表示候选构建失败，当前快照保持不变。
	RuleErrors []rules.BuildError
	// Categories 列出被排除的分类。
	Categories risk.Report
	// Profiles 列出被排除的问题档案。
	Profiles risk.Report
}

// Failed 报告候选快照是否构建失败（未替换当前快照）。
func (r Result) Failed() bool { return len(r.RuleErrors) > 0 }

// SafeValues 是问题档案提供的安全值查询，方法集与 adapter.SafeValues 一致，
// 因此可直接传给协议插件而无需 snapshot 依赖 adapter。
type SafeValues interface {
	SafeValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool)
}

// Index 是快照中的自定义分类索引，是 risk.Index 的别名，使下游无需 import risk 即可声明参数类型。
type Index = risk.Index

// Snapshot 是某一时刻生效的不可变配置集合。
type Snapshot struct {
	// Version 是快照版本，由调用方（例如数据库中的配置修订号）提供。
	Version int64
	// BuiltAt 是构建时间。
	BuiltAt time.Time
	// rules 是规则匹配器。保持未导出，使下游只通过 Snapshot 的方法访问规则。
	rules *rules.Matcher
	// index 是通过校验的分类索引；profiles 是通过校验且互不冲突的问题档案集。
	index    risk.Index
	profiles *risk.ProfileSet
}

// MatchResult 是一次规则匹配的结果。它是 rules.Result 的别名，使调用方可以只依赖本包。
type MatchResult = rules.Result

// Match 在文本上执行规则匹配。结果不含原文片段。
func (s *Snapshot) Match(text string) MatchResult {
	return s.rules.Match(text)
}

// Categories 返回自定义分类索引（含禁用的分类，按优先级排序；注入使用 Enabled()）。
// 索引不可变，可并发读取；返回的分类只可读取。
func (s *Snapshot) Categories() Index {
	return s.index
}

// SafeValues 返回问题档案提供的安全值查询。没有档案时返回的查询对任何问题都报告“无安全值”，
// 不会为 nil。
func (s *Snapshot) SafeValues() SafeValues {
	return s.profiles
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

// TryReplace 用 in 构建候选快照，仅当规则构建通过时才原子替换当前快照。
// 规则非法时返回全部错误且当前快照保持不变；非法的分类与问题档案被排除并写入返回值，不阻止替换。
func (h *Holder) TryReplace(version int64, in Input) Result {
	matcher, errs := rules.Build(in.Rules)
	index, catReport := risk.BuildIndex(in.Categories)
	profiles, profReport := risk.BuildProfiles(in.Profiles)
	res := Result{RuleErrors: errs, Categories: catReport, Profiles: profReport}
	if res.Failed() {
		return res
	}
	h.p.Store(&Snapshot{
		Version: version, BuiltAt: time.Now(),
		rules: matcher, index: index, profiles: profiles,
	})
	return res
}
