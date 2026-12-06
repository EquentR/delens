// Package custom 实现问题注入、替换改写、上游响应解析与回填应用（TASK-14 / ADR-0010）。
//
// 本包提供两个核心入口：
//   - PlanRequest：依据快照中启用的可注入分类与全局注入模式，为请求生成注入/替换计划；
//   - Resolve：解析上游响应，映射注入答案，评估触发条件，应用回填/合成替换题，剥离注入题。
//
// 本包自身不 import internal/router，避免循环依赖（router → custom 是允许的方向）。
// 装配层通过薄适配把 PlanRequest/Resolve 包裹为满足 router.Customizer 接口的实现。
//
// 注入命名规则（ADR-0007 第 3 条）：注入题题号/name 为 "__delens_<code>"，
// 由 domain.InjectedID 生成，domain.IsInjectedID 负责校验。
package custom

import (
	"fmt"
	"sort"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/snapshot"
)

// Plan 是一次请求的注入计划，由 PlanRequest 产生，原样交还给 Resolve。
type Plan struct {
	// Request 是实际发给上游的请求（已注入或替换改写）。nil 表示无改写，使用原请求。
	Request *domain.ParsedRequest
	// Injected 是本次实际注入的分类 code（按注入顺序，即降序优先级）。
	Injected []string
	// Skipped 是因题数预算被跳过的分类 code（同样按优先级排序）。
	// 因请求不含目标题而被过滤的分类不计入此列（ADR-0010）。
	Skipped []string
	// Categories 是按注入顺序持有的分类（含可选回填映射），供 Resolve 使用。
	// 调用方（路由）不解读它，只在 Plan 与 Resolve 之间传递。
	Categories []risk.Category
	// ReplacedTargets 记录替换模式下被移除的调用方原题下标（升序，对应 original.Questions）。
	// 追加模式下恒为空。
	ReplacedTargets []int
}

// Outcome 是 Resolve 的结果。
type Outcome struct {
	// Body 是返回给调用方的响应体：注入题答案已剥离，按原题序返回；
	// 触发分类的目标问题已被 HighRisk 模板覆盖，替换模式下未触发的目标问题由 Safe 模板合成。
	Body []byte
	// Results 是各自定义分类的结果摘要，供写入 audit.Event.QuestionResults；不含任何原文。
	Results []audit.QuestionResult
}

// PlanRequest 依据快照中开启参与注入的分类与全局注入模式，为 req 制定注入/替换计划。
func PlanRequest(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (Plan, error) {
	return PlanRequestForGroup(ad, req, snap, nil)
}

// PlanRequestForGroup 按可选策略组覆写后的注入分类子集与注入模式，为 req 制定注入/替换计划。
func PlanRequestForGroup(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot, groupID *int64) (Plan, error) {
	return planWithCategories(ad, req, snap.InjectableFor(groupID), snap.EffectiveInjectionMode(groupID))
}

// PlanRequestAlwaysOnly 仅依据快照中开启无规则始终注入（Enabled && Inject && AlwaysInject）的分类，
// 为未命中规则且未采样的非透传请求制定注入/替换计划。
func PlanRequestAlwaysOnly(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (Plan, error) {
	return PlanRequestAlwaysOnlyForGroup(ad, req, snap, nil)
}

// PlanRequestAlwaysOnlyForGroup 按可选策略组覆写后的分类子集与注入模式，仅抽取适用的 always_inject 分类制定计划。
func PlanRequestAlwaysOnlyForGroup(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot, groupID *int64) (Plan, error) {
	return planWithCategories(ad, req, snap.AlwaysInjectableFor(groupID), snap.EffectiveInjectionMode(groupID))
}

// HasAlwaysInjectCandidates 报告非透传请求 req 在全局配置下是否存在至少一条适用的 always_inject 分类。
func HasAlwaysInjectCandidates(req *domain.ParsedRequest, snap *snapshot.Snapshot) bool {
	return HasAlwaysInjectCandidatesForGroup(req, snap, nil)
}

// HasAlwaysInjectCandidatesForGroup 报告非透传请求 req 在指定策略组下是否存在至少一条适用的 always_inject 分类。
func HasAlwaysInjectCandidatesForGroup(req *domain.ParsedRequest, snap *snapshot.Snapshot, groupID *int64) bool {
	if req == nil || req.Passthrough || snap == nil {
		return false
	}
	always := snap.AlwaysInjectableFor(groupID)
	if len(always) == 0 {
		return false
	}
	callerByID := indexCallerQuestions(req)
	for _, cat := range always {
		if cat.Backfill == nil {
			return true
		}
		if _, ok := callerByID[cat.Backfill.Target.ID]; ok {
			return true
		}
	}
	return false
}

func indexCallerQuestions(req *domain.ParsedRequest) map[string]domain.Question {
	callerByID := make(map[string]domain.Question, len(req.Questions))
	for _, q := range req.CallerQuestions() {
		if q.ID != "" {
			if _, exists := callerByID[q.ID]; !exists {
				callerByID[q.ID] = q
			}
		}
	}
	return callerByID
}

func planWithCategories(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, injectable []risk.Category, mode domain.InjectionMode) (Plan, error) {
	if req.Passthrough {
		return Plan{}, fmt.Errorf("%w：请求被标记为透传，不能注入", adapter.ErrPassthrough)
	}

	if len(injectable) == 0 {
		return Plan{}, nil
	}

	// 建立调用方原题索引（不含匿名题与注入题），用于按请求过滤无关回填分类（ADR-0010 §3）。
	callerByID := indexCallerQuestions(req)

	candidates := make([]risk.Category, 0, len(injectable))
	for _, cat := range injectable {
		if cat.Backfill != nil {
			if _, ok := callerByID[cat.Backfill.Target.ID]; !ok {
				// 请求中不包含该分类绑定的回填目标题：静默跳过，不发往上游，不计入 Skipped。
				continue
			}
		}
		candidates = append(candidates, cat)
	}
	if len(candidates) == 0 {
		return Plan{}, nil
	}

	if mode == domain.InjectionModeReplace {
		return planReplace(ad, req, candidates, callerByID)
	}
	return planAppend(ad, req, candidates)
}

func planAppend(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, candidates []risk.Category) (Plan, error) {
	budget := ad.Limits().MaxQuestions - len(req.Questions)
	var toInject []risk.Category
	var skipped []string
	for _, cat := range candidates {
		if len(toInject) < budget {
			toInject = append(toInject, cat)
		} else {
			skipped = append(skipped, cat.Code)
		}
	}
	if len(toInject) == 0 {
		return Plan{Skipped: skipped}, nil
	}
	specs := buildSpecs(ad.Protocol(), toInject)
	injected, err := ad.Inject(req, specs)
	if err != nil {
		return Plan{}, fmt.Errorf("注入问题失败：%w", err)
	}
	return Plan{
		Request:    injected,
		Injected:   categoryCodes(toInject),
		Skipped:    skipped,
		Categories: toInject,
	}, nil
}

func planReplace(
	ad adapter.ProtocolAdapter,
	req *domain.ParsedRequest,
	candidates []risk.Category,
	callerByID map[string]domain.Question,
) (Plan, error) {
	// 按目标题分组，组内保持既有的优先级顺序。
	groups := make(map[string][]risk.Category)
	for _, cat := range candidates {
		if cat.Backfill != nil {
			tid := cat.Backfill.Target.ID
			groups[tid] = append(groups[tid], cat)
		}
	}

	// 前置检查每个目标题组是否具备可替换资格：
	// 1) 组内所有分类标准类型与调用方原题一致；
	// 2) 组内所有分类的 Safe 与 HighRisk 模板均可针对该原题成功渲染（防止触发高风险时无法合成）。
	replaceable := make(map[string]bool, len(groups))
	for tid, grp := range groups {
		targetQ := callerByID[tid]
		ok := true
		for _, cat := range grp {
			if cat.Kind != targetQ.Kind {
				ok = false
				break
			}
			safeVal := cat.Backfill.Safe.Standard(cat.Kind)
			if _, err := ad.Render(req, targetQ, safeVal); err != nil {
				ok = false
				break
			}
			highVal := cat.Backfill.HighRisk.Standard(cat.Kind)
			if _, err := ad.Render(req, targetQ, highVal); err != nil {
				ok = false
				break
			}
		}
		replaceable[tid] = ok
	}

	maxQ := ad.Limits().MaxQuestions
	currentCount := len(req.Questions)
	replacedTarget := make(map[string]bool, len(groups))
	fallbackTarget := make(map[string]bool, len(groups))
	var (
		toInject        []risk.Category
		skipped         []string
		replacedIndices []int
	)

	for _, cat := range candidates {
		if cat.Backfill == nil {
			// 纯审计观测分类：始终以追加方式注入，不触发原题替换。
			if currentCount+1 <= maxQ {
				toInject = append(toInject, cat)
				currentCount++
			} else {
				skipped = append(skipped, cat.Code)
			}
			continue
		}

		tid := cat.Backfill.Target.ID
		if replacedTarget[tid] {
			// 已随同组最高优先级成员一并原子接管
			continue
		}
		if fallbackTarget[tid] {
			// 已标记退回追加：按全局优先级逐条竞争剩余预算，避免优先级反转。
			if currentCount+1 <= maxQ {
				toInject = append(toInject, cat)
				currentCount++
			} else {
				skipped = append(skipped, cat.Code)
			}
			continue
		}

		grp := groups[tid]
		// 原子接管判断 + 防漏审保护：只有预算容纳该目标题对应的全部分类时才移除原题。
		if replaceable[tid] && currentCount-1+len(grp) <= maxQ {
			replacedTarget[tid] = true
			replacedIndices = append(replacedIndices, callerByID[tid].Index)
			toInject = append(toInject, grp...)
			currentCount = currentCount - 1 + len(grp)
		} else {
			// 不可替换或预算不足：标记退回追加，仅处理当前分类，组内后续较低优先级成员留在外层按全局优先级顺序竞争。
			fallbackTarget[tid] = true
			if currentCount+1 <= maxQ {
				toInject = append(toInject, cat)
				currentCount++
			} else {
				skipped = append(skipped, cat.Code)
			}
		}
	}

	if len(toInject) == 0 {
		return Plan{Skipped: skipped}, nil
	}

	sort.Ints(replacedIndices)
	sort.SliceStable(toInject, func(i, j int) bool {
		if toInject[i].Priority != toInject[j].Priority {
			return toInject[i].Priority > toInject[j].Priority
		}
		return toInject[i].Code < toInject[j].Code
	})

	specs := buildSpecs(ad.Protocol(), toInject)
	var (
		rewritten *domain.ParsedRequest
		err       error
	)
	if len(replacedIndices) > 0 {
		rewritten, err = ad.Rewrite(req, specs, replacedIndices)
	} else {
		rewritten, err = ad.Inject(req, specs)
	}
	if err != nil {
		return Plan{}, fmt.Errorf("构造上游注入/替换请求失败：%w", err)
	}
	return Plan{
		Request:         rewritten,
		Injected:        categoryCodes(toInject),
		Skipped:         skipped,
		Categories:      toInject,
		ReplacedTargets: replacedIndices,
	}, nil
}

func buildSpecs(proto domain.Protocol, cats []risk.Category) []domain.QuestionSpec {
	specs := make([]domain.QuestionSpec, len(cats))
	for i, cat := range cats {
		specs[i] = cat.Spec(proto)
	}
	return specs
}

func categoryCodes(cats []risk.Category) []string {
	codes := make([]string, len(cats))
	for i, cat := range cats {
		codes[i] = cat.Code
	}
	return codes
}

// Resolve 解析上游响应，映射注入答案，评估触发条件，应用回填/合成替换题，剥离注入题。
func Resolve(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, plan Plan, upstreamBody []byte) (Outcome, error) {
	wr := original
	if plan.Request != nil {
		wr = plan.Request
	}

	ua, err := ad.ParseUpstream(wr, upstreamBody)
	if err != nil {
		return Outcome{}, fmt.Errorf("解析上游响应失败：%w", err)
	}

	replacedSet := make(map[int]bool, len(plan.ReplacedTargets))
	for _, origIdx := range plan.ReplacedTargets {
		replacedSet[origIdx] = true
	}

	overrides := make(map[int]adapter.Answer)
	results := make([]audit.QuestionResult, 0, len(plan.Categories))

	for _, cat := range plan.Categories {
		qr, shouldOverride, overrideAns, renderErr := processCategory(ad, original, wr, ua, cat)
		results = append(results, qr)
		if renderErr != nil && cat.Backfill != nil {
			// 替换模式下，被接管目标题的高风险回填渲染失败绝不可回落为 Safe，必须报错触发 UPSTREAM_FALLBACK（规格 §4.3.3）。
			if tq, ok := findTargetQuestion(original, cat.Backfill.Target.ID); ok && replacedSet[tq.Index] {
				return Outcome{}, fmt.Errorf("被替换目标题 %q 的高风险回填渲染失败：%w", tq.ID, renderErr)
			}
		}
		if shouldOverride {
			// 多分类争用同一目标时，优先级较高的分类先处理，其覆盖不可被后来者替换。
			if _, already := overrides[overrideAns.Index]; !already {
				overrides[overrideAns.Index] = overrideAns
			}
		}
	}

	// 替换模式下，所有被移除的调用方原题都必须有最终答案：
	// 已触发的已在 overrides 中取得最高优先级触发者的 HighRisk；
	// 未触发的取该目标下本次实际注入的最高优先级分类的 Safe 模板合成。
	for _, origIdx := range plan.ReplacedTargets {
		if _, already := overrides[origIdx]; already {
			continue
		}
		if origIdx < 0 || origIdx >= len(original.Questions) || original.Questions[origIdx].Injected {
			return Outcome{}, fmt.Errorf("被替换的调用方题下标 %d 非法", origIdx)
		}
		targetQ := original.Questions[origIdx]
		ans, err := renderSafeForTarget(ad, original, targetQ, plan.Categories)
		if err != nil {
			return Outcome{}, err
		}
		overrides[origIdx] = ans
	}

	var body []byte
	if len(plan.ReplacedTargets) > 0 {
		body, err = ad.AssembleReplaced(original, wr, plan.ReplacedTargets, upstreamBody, overrides)
	} else {
		body, err = ad.Assemble(wr, upstreamBody, overrides)
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("组装响应失败：%w", err)
	}

	return Outcome{Body: body, Results: results}, nil
}

func renderSafeForTarget(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, targetQ domain.Question, cats []risk.Category) (adapter.Answer, error) {
	for _, cat := range cats {
		if cat.Backfill == nil || cat.Backfill.Target.ID != targetQ.ID {
			continue
		}
		safeVal := cat.Backfill.Safe.Standard(cat.Kind)
		ans, err := ad.Render(original, targetQ, safeVal)
		if err != nil {
			return adapter.Answer{}, fmt.Errorf("分类 %q 渲染被替换题 %q 的安全答案失败：%w", cat.Code, targetQ.ID, err)
		}
		return ans, nil
	}
	return adapter.Answer{}, fmt.Errorf("被替换题 %q 缺少对应的接管分类，无法合成安全答案", targetQ.ID)
}

func processCategory(
	ad adapter.ProtocolAdapter,
	original *domain.ParsedRequest,
	injectedReq *domain.ParsedRequest,
	ua *adapter.UpstreamAnswers,
	cat risk.Category,
) (qr audit.QuestionResult, shouldOverride bool, overrideAns adapter.Answer, renderErr error) {
	qrBase := audit.QuestionResult{Code: cat.Code, Kind: cat.Kind}

	// 纯审计观测分类（Backfill == nil）：解析标准层并记录摘要，triggered 恒为 false，不覆盖调用方答案。
	if cat.Backfill == nil {
		result, degraded := evaluateObservation(ad, injectedReq, ua, cat)
		if degraded {
			qr = qrBase
			qr.Degraded = true
			return qr, false, adapter.Answer{}, nil
		}
		return buildNormalResult(qrBase, cat, result, false), false, adapter.Answer{}, nil
	}

	result, degraded, triggered := evaluateCategory(ad, injectedReq, ua, cat)
	if degraded {
		qr = qrBase
		qr.Degraded = true
		qr.Triggered = triggered // close 策略下 triggered=true
	} else {
		qr = buildNormalResult(qrBase, cat, result, triggered)
	}

	if !triggered {
		return qr, false, adapter.Answer{}, nil
	}

	ans, err := renderBackfill(ad, original, cat)
	if err != nil {
		return qr, false, adapter.Answer{}, err
	}
	return qr, true, ans, nil
}

func evaluateObservation(
	ad adapter.ProtocolAdapter,
	injectedReq *domain.ParsedRequest,
	ua *adapter.UpstreamAnswers,
	cat risk.Category,
) (result domain.StandardResult, degraded bool) {
	injectedID := domain.InjectedID(cat.Code)
	injectedAns, found := ua.Injected[injectedID]
	if !found {
		return domain.StandardResult{}, true
	}
	injectedQ, ok := findInjectedQuestion(injectedReq, cat.Code)
	if !ok {
		return domain.StandardResult{}, true
	}
	res, err := ad.ToStandard(injectedReq, injectedQ, injectedAns)
	if err != nil || res.Refusal != nil || res.Kind != cat.Kind {
		return domain.StandardResult{}, true
	}
	return res, false
}

func evaluateCategory(
	ad adapter.ProtocolAdapter,
	injectedReq *domain.ParsedRequest,
	ua *adapter.UpstreamAnswers,
	cat risk.Category,
) (result domain.StandardResult, degraded, triggered bool) {
	injectedID := domain.InjectedID(cat.Code)
	injectedAns, found := ua.Injected[injectedID]
	if !found {
		return degradeAs(cat.Degrade)
	}
	injectedQ, ok := findInjectedQuestion(injectedReq, cat.Code)
	if !ok {
		return degradeAs(cat.Degrade)
	}
	var err error
	result, err = ad.ToStandard(injectedReq, injectedQ, injectedAns)
	if err != nil {
		return degradeAs(cat.Degrade)
	}
	if result.Refusal != nil {
		return degradeAs(cat.Degrade)
	}
	t, err := cat.Triggered(result)
	if err != nil {
		return degradeAs(cat.Degrade)
	}
	return result, false, t
}

func degradeAs(degrade risk.DegradePolicy) (domain.StandardResult, bool, bool) {
	return domain.StandardResult{}, true, degrade == risk.DegradeClose
}

func buildNormalResult(base audit.QuestionResult, cat risk.Category, result domain.StandardResult, triggered bool) audit.QuestionResult {
	base.SourceType = result.SourceQuestionType
	base.Triggered = triggered
	switch {
	case result.Binary != nil:
		p := result.Binary.Probability
		base.Probability = &p
	case result.Categorical != nil:
		key, _ := domain.OptionKey(result.Categorical.SelectedValue)
		normMap, normErr := domain.NormalizeMap(result.Categorical.Probabilities)
		var probs []float64
		if normErr == nil && len(cat.Question.Options) > 0 {
			probs = make([]float64, len(cat.Question.Options))
		}
		for i, o := range cat.Question.Options {
			if k, err := domain.OptionKey(o.Value); err == nil {
				if k == key && base.OptionIndex == nil {
					idx := i
					base.OptionIndex = &idx
				}
				if probs != nil {
					probs[i] = normMap[k]
				}
			}
		}
		if len(probs) > 0 {
			base.Probabilities = probs
		}
	case result.Ordinal != nil:
		probs, err := domain.LevelProbabilities(result.Ordinal.Probabilities, result.Ordinal.LevelCount)
		if err == nil {
			if norm, err := domain.Normalize(probs); err == nil {
				lvl := domain.Argmax(norm)
				base.Level = &lvl
				base.Probabilities = norm
			}
		}
	}
	return base
}

func renderBackfill(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, cat risk.Category) (adapter.Answer, error) {
	if cat.Backfill == nil {
		return adapter.Answer{}, fmt.Errorf("分类 %q 没有回填映射", cat.Code)
	}
	targetID := cat.Backfill.Target.ID
	if targetID == "" {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 ID 为空", cat.Code)
	}
	if domain.IsInjectedID(targetID) {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 %q 指向注入命名空间，拒绝写入", cat.Code, targetID)
	}
	targetQ, ok := findTargetQuestion(original, targetID)
	if !ok {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 %q 在原请求中不存在", cat.Code, targetID)
	}
	highRiskVal := cat.Backfill.HighRisk.Standard(cat.Kind)
	ans, err := ad.Render(original, targetQ, highRiskVal)
	if err != nil {
		return adapter.Answer{}, fmt.Errorf("分类 %q 渲染 HighRisk 回填答案失败：%w", cat.Code, err)
	}
	return ans, nil
}

func findInjectedQuestion(req *domain.ParsedRequest, code string) (domain.Question, bool) {
	id := domain.InjectedID(code)
	for _, q := range req.Questions {
		if q.Injected && q.ID == id {
			return q, true
		}
	}
	return domain.Question{}, false
}

func findTargetQuestion(original *domain.ParsedRequest, targetID string) (domain.Question, bool) {
	for _, q := range original.Questions {
		if !q.Injected && q.ID == targetID {
			return q, true
		}
	}
	return domain.Question{}, false
}
