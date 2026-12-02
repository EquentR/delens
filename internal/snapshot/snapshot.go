// Package snapshot 提供不可变的配置快照及其原子持有者。
//
// 快照把规则匹配器、自定义分类索引（risk.Index）与问题档案集（risk.ProfileSet）作为一个整体构建、
// 整体替换：任何一方构建失败都不会替换当前快照（G5），不会出现半新半旧的状态。
// 下游（router、gateway）只通过 Snapshot 的方法访问这些内容，从而无需 import rules（5.4 节包依赖方向）。
package snapshot

import (
	"math"
	"sync/atomic"
	"time"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
)

// Input 是构建一个候选快照所需的全部配置定义。
type Input struct {
	Rules                   []rules.Definition
	Categories              []risk.Category
	Profiles                []risk.Profile
	InjectionMode           domain.InjectionMode
	BlindSampleRate         float64
	CaptureTriggeredPayload bool
}

// Result 是一次 TryReplace 的结果。
//
// 规则与分类/档案的处理采用不同策略（规格 §4.1 / TASK-13 Acceptance）：
//
//   - 规则：任意规则非法 → 整个候选失败（Failed()=true），当前快照保持不变（G5）。
//     规则匹配器构建是全有全无的：一条非法规则无法安全忽略，因为它可能覆盖其他规则的命中结果。
//
//   - 分类/档案：非法项被排除出本次快照（Excluded 非空），其余项继续生效；这不算构建失败
//     （Failed()=false），替换照常进行（G5 在分类侧体现为"部分生效"而非"全部阻止"）。
//     这一不对称设计使校验规则升级后库中已有的旧格式分类可以被跳过，而不是让整个快照停更。
//
// 因此 Failed() 只检查 RuleErrors，分类/档案被排除不影响 Failed()。
// 调用方应为 Categories.Excluded 与 Profiles.Excluded 中的每一项记录告警。
type Result struct {
	// RuleErrors 非空表示候选构建失败，当前快照保持不变。
	RuleErrors []rules.BuildError
	// Categories 列出被排除的分类（非法项）。非空时分类侧部分失效，但不阻止快照替换。
	Categories risk.Report
	// Profiles 列出被排除的问题档案（非法项）。非空时档案侧部分失效，但不阻止快照替换。
	Profiles risk.Report
}

// Failed 报告候选快照是否因规则错误而未替换当前快照（G5 规则侧）。
//
// 只检查规则错误：分类/档案被部分排除不算失败，快照仍会更新（规格 §4.1）。
// 若 Categories.Excluded 或 Profiles.Excluded 非空，调用方应额外记录告警。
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
	// Warnings 是构建本次快照时被排除的配置项（非法分类/问题档案）的中文说明，
	// 供管理界面向管理员展示——这些配置行存在于库中但未生效，静默忽略会让
	// 管理员误以为配置已生效。说明中可含配置项的标识符与字段值（如分类 code），
	// 它们是管理员自己写入的配置而非调用方请求原文；调用方载荷内容永远不会进入这里。
	Warnings []string
	// rules 是规则匹配器。保持未导出，使下游只通过 Snapshot 的方法访问规则。
	rules *rules.Matcher
	// index 是通过校验的分类索引；profiles 是通过校验且互不冲突的问题档案集。
	index                   risk.Index
	profiles                *risk.ProfileSet
	injectionMode           domain.InjectionMode
	blindSampleRate         float64
	captureTriggeredPayload bool
}

// MatchResult 是一次规则匹配的结果。它是 rules.Result 的别名，使调用方可以只依赖本包。
type MatchResult = rules.Result

// Match 在文本上执行规则匹配。结果不含原文片段。
func (s *Snapshot) Match(text string) MatchResult {
	return s.rules.Match(text)
}

// Categories 返回自定义分类索引（含禁用的分类，按优先级排序；注入使用 Injectable()）。
// 索引不可变，可并发读取；返回的分类只可读取。
func (s *Snapshot) Categories() Index {
	return s.index
}

// SafeValues 返回问题档案提供的安全值查询。没有档案时返回的查询对任何问题都报告“无安全值”，
// 不会为 nil。
func (s *Snapshot) SafeValues() SafeValues {
	return s.profiles
}

// InjectionMode 返回当前快照的全局自定义分类映射模式（append / replace），未设置时默认 append。
func (s *Snapshot) InjectionMode() domain.InjectionMode {
	if domain.ValidInjectionMode(s.injectionMode) {
		return s.injectionMode
	}
	return domain.InjectionModeAppend
}

// BlindSampleRate 返回当前快照的盲测采样率（0~1，0 表示关闭）。
func (s *Snapshot) BlindSampleRate() float64 {
	return s.blindSampleRate
}

// CaptureTriggeredPayload 报告当前快照是否开启“命中分类阈值时留存完整请求内容”（默认 false）。
func (s *Snapshot) CaptureTriggeredPayload() bool {
	return s.captureTriggeredPayload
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

// exclusionWarnings 把被排除的分类/档案格式化为面向管理员的中文告警。
// 告警面向"写入这些配置的管理员"展示，可含配置标识符与字段值（他们自己的输入），
// 但不含任何调用方请求原文——配置校验路径根本不接触调用方载荷。
func exclusionWarnings(cats, profs risk.Report) []string {
	var out []string
	for _, ex := range cats.Excluded {
		for _, is := range ex.Issues {
			out = append(out, "分类 "+ex.Key+" 被排除："+is.String())
		}
	}
	for _, ex := range profs.Excluded {
		for _, is := range ex.Issues {
			out = append(out, "问题档案 "+ex.Key+" 被排除："+is.String())
		}
	}
	return out
}

// TryReplace 用 in 构建候选快照，仅当规则构建通过时才原子替换当前快照（G5 规则侧）。
// 规则非法时 Failed()=true，返回全部错误，当前快照保持不变。
// 非法的分类与问题档案被排除并写入返回值的 Categories/Profiles，不阻止快照替换（规格 §4.1）。
// extraWarnings 是加载阶段已产生的告警（如数据库行无法解析被跳过），与排除项告警一起并入快照。
func (h *Holder) TryReplace(version int64, in Input, extraWarnings ...string) Result {
	matcher, errs := rules.Build(in.Rules)
	index, catReport := risk.BuildIndex(in.Categories)
	profiles, profReport := risk.BuildProfiles(in.Profiles)
	res := Result{RuleErrors: errs, Categories: catReport, Profiles: profReport}
	if res.Failed() {
		return res
	}
	mode := in.InjectionMode
	if !domain.ValidInjectionMode(mode) {
		mode = domain.InjectionModeAppend
	}
	sampleRate := in.BlindSampleRate
	if math.IsNaN(sampleRate) || math.IsInf(sampleRate, 0) || sampleRate < 0 || sampleRate > 1 {
		sampleRate = 0
	}
	warnings := append(append([]string(nil), extraWarnings...), exclusionWarnings(catReport, profReport)...)
	h.p.Store(&Snapshot{
		Version: version, BuiltAt: time.Now(),
		Warnings:                warnings,
		rules:                   matcher,
		index:                   index,
		profiles:                profiles,
		injectionMode:           mode,
		blindSampleRate:         sampleRate,
		captureTriggeredPayload: in.CaptureTriggeredPayload,
	})
	return res
}
