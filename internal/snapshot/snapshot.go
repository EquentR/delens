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

// PolicyGroup 是绑定在调用方 API Key 上的可复用策略覆写定义（P1-7）。
// 仅可覆盖注入模式、注入分类子集与盲测采样率；规则匹配与问题档案维持全局生效。
type PolicyGroup struct {
	ID   int64
	Name string
	// InjectionMode 为空表示继承全局；否则为 append、replace 或 full_replace。
	InjectionMode domain.InjectionMode
	// CategoryCodes 为 nil 表示继承全局启用注入分类；非 nil（含空切片）时仅注入该子集内已启用且 inject=true 的分类。
	CategoryCodes *[]string
	// BlindSampleRate 为 nil 表示继承全局盲测采样率；非 nil 时取 [0, 1] 覆盖。
	BlindSampleRate *float64
}

// Input 是构建一个候选快照所需的全部配置定义。
type Input struct {
	Rules                   []rules.Definition
	Categories              []risk.Category
	Profiles                []risk.Profile
	PolicyGroups            []PolicyGroup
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
	policyGroups            map[int64]compiledPolicyGroup
	injectionMode           domain.InjectionMode
	blindSampleRate         float64
	captureTriggeredPayload bool
}

type compiledPolicyGroup struct {
	injectionMode     domain.InjectionMode
	hasCategoryFilter bool
	categorySet       map[string]struct{}
	blindSampleRate   *float64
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

// SynthesisValues 是问题档案提供的档案合成查询（ADR-0011）：仅对开启合成许可的档案报告安全值。
type SynthesisValues interface {
	SynthesisValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool)
}

// SynthesisValues 返回档案合成查询。没有档案时对任何问题都报告“不可合成”，不会为 nil。
func (s *Snapshot) SynthesisValues() SynthesisValues {
	return s.profiles
}

// InjectionMode 返回当前快照的全局自定义分类映射模式（append / replace / full_replace），未设置时默认 append。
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

func (s *Snapshot) lookupGroup(groupID *int64) (compiledPolicyGroup, bool) {
	if s == nil || groupID == nil || len(s.policyGroups) == 0 {
		return compiledPolicyGroup{}, false
	}
	g, ok := s.policyGroups[*groupID]
	return g, ok
}

// EffectiveInjectionMode 解析指定策略组生效的注入模式；未绑定或未覆盖时回落全局模式。
func (s *Snapshot) EffectiveInjectionMode(groupID *int64) domain.InjectionMode {
	if g, ok := s.lookupGroup(groupID); ok && domain.ValidInjectionMode(g.injectionMode) {
		return g.injectionMode
	}
	return s.InjectionMode()
}

// EffectiveBlindSampleRate 解析指定策略组生效的盲测采样率；未绑定或未覆盖时回落全局采样率。
func (s *Snapshot) EffectiveBlindSampleRate(groupID *int64) float64 {
	if g, ok := s.lookupGroup(groupID); ok && g.blindSampleRate != nil {
		return *g.blindSampleRate
	}
	return s.BlindSampleRate()
}

// InjectableFor 返回指定策略组生效的可注入分类列表（保留快照优先级排序）；未设分类覆盖时返回全局 Injectable()。
func (s *Snapshot) InjectableFor(groupID *int64) []risk.Category {
	return s.filterCategoriesForGroup(groupID, s.index.Injectable())
}

// AlwaysInjectableFor 返回指定策略组生效的“无规则始终注入”分类列表；未设分类覆盖时返回全局 AlwaysInjectable()。
func (s *Snapshot) AlwaysInjectableFor(groupID *int64) []risk.Category {
	return s.filterCategoriesForGroup(groupID, s.index.AlwaysInjectable())
}

func (s *Snapshot) filterCategoriesForGroup(groupID *int64, base []risk.Category) []risk.Category {
	g, ok := s.lookupGroup(groupID)
	if !ok || !g.hasCategoryFilter {
		return base
	}
	if len(g.categorySet) == 0 {
		return nil
	}
	out := make([]risk.Category, 0, len(base))
	for _, cat := range base {
		if _, match := g.categorySet[cat.Code]; match {
			out = append(out, cat)
		}
	}
	return out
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
	if !validSampleRate(sampleRate) {
		sampleRate = 0
	}
	groups := compilePolicyGroups(in.PolicyGroups)
	warnings := append(append([]string(nil), extraWarnings...), exclusionWarnings(catReport, profReport)...)
	h.p.Store(&Snapshot{
		Version: version, BuiltAt: time.Now(),
		Warnings:                warnings,
		rules:                   matcher,
		index:                   index,
		profiles:                profiles,
		policyGroups:            groups,
		injectionMode:           mode,
		blindSampleRate:         sampleRate,
		captureTriggeredPayload: in.CaptureTriggeredPayload,
	})
	return res
}

func validSampleRate(r float64) bool {
	return !math.IsNaN(r) && !math.IsInf(r, 0) && r >= 0 && r <= 1
}

func compilePolicyGroups(in []PolicyGroup) map[int64]compiledPolicyGroup {
	if len(in) == 0 {
		return nil
	}
	out := make(map[int64]compiledPolicyGroup, len(in))
	for _, g := range in {
		var compiled compiledPolicyGroup
		if domain.ValidInjectionMode(g.InjectionMode) {
			compiled.injectionMode = g.InjectionMode
		}
		if g.CategoryCodes != nil {
			compiled.hasCategoryFilter = true
			compiled.categorySet = make(map[string]struct{}, len(*g.CategoryCodes))
			for _, code := range *g.CategoryCodes {
				if code != "" {
					compiled.categorySet[code] = struct{}{}
				}
			}
		}
		if g.BlindSampleRate != nil && validSampleRate(*g.BlindSampleRate) {
			r := *g.BlindSampleRate
			compiled.blindSampleRate = &r
		}
		out[g.ID] = compiled
	}
	return out
}
