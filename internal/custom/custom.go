// Package custom 实现问题注入、上游响应解析与回填应用（TASK-14）。
//
// 本包提供两个核心入口：
//   - PlanRequest：依据快照中启用的分类，为请求生成注入计划；
//   - Resolve：解析上游响应，映射注入答案，评估触发条件，应用回填，剥离注入题。
//
// 本包自身不 import internal/router，避免循环依赖（router → custom 是允许的方向）。
// TASK-18 装配层通过薄适配把 PlanRequest/Resolve 包裹为满足 router.Customizer 接口的实现。
//
// 注入命名规则（ADR-0007 第 3 条）：注入题题号/name 为 "__delens_<code>"，
// 由 domain.InjectedID 生成，domain.IsInjectedID 负责校验。
package custom

import (
	"fmt"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/snapshot"
)

// Plan 是一次请求的注入计划，由 PlanRequest 产生，原样交还给 Resolve。
// 供 TASK-18 装配层使用：装配层把 PlanRequest/Resolve 包裹为满足 router.Customizer
// 接口的薄适配时，可以把本类型嵌入 router.Plan.Data。
type Plan struct {
	// Request 是实际发给上游的请求（已注入）。nil 表示无注入，使用原请求。
	Request *domain.ParsedRequest
	// Injected 是本次实际注入的分类 code（按注入顺序，即降序优先级）。
	Injected []string
	// Skipped 是因题数预算被跳过的启用分类 code（同样按优先级排序）。
	Skipped []string
	// categories 是按注入顺序持有的分类（含回填映射），供 Resolve 使用。
	// 此字段不对外暴露；TASK-18 装配层把整个 Plan 存入 router.Plan.Data，路由不解读它。
	categories []risk.Category
}

// Outcome 是 Resolve 的结果。
type Outcome struct {
	// Body 是返回给调用方的响应体：注入题答案已剥离，触发分类的目标问题答案已被 HighRisk 模板覆盖。
	Body []byte
	// Results 是各自定义分类的结果摘要，供写入 audit.Event.QuestionResults；不含任何原文。
	Results []audit.QuestionResult
}

// PlanRequest 依据快照中启用的分类为 req 制定注入计划。
//
// 执行流程：
//  1. 若 req.Passthrough 为 true，返回 adapter.ErrPassthrough（防御性拒绝，
//     调用方已占用 __delens_ 前缀的情况由 Parse 阶段已标透传，路由不会调用 Plan，
//     但本函数仍做防御）；
//  2. 从 snap.Categories().Enabled() 取启用分类（已按优先级降序排序）；
//  3. 按优先级截断至题数预算（MaxQuestions - 当前题数），多余的分类记入 Skipped；
//  4. 把待注入分类渲染为 QuestionSpec，经 ad.Inject 追加到题序末尾；
//  5. 无可注入分类时返回 Request 为 nil 的空计划（路由直接使用原请求）。
func PlanRequest(ad adapter.ProtocolAdapter, req *domain.ParsedRequest, snap *snapshot.Snapshot) (Plan, error) {
	// 防御：透传请求不能注入
	if req.Passthrough {
		return Plan{}, fmt.Errorf("%w：请求被标记为透传，不能注入", adapter.ErrPassthrough)
	}

	enabled := snap.Categories().Enabled()
	if len(enabled) == 0 {
		return Plan{}, nil
	}

	// 计算预算：剩余可追加的注入题数
	budget := ad.Limits().MaxQuestions - len(req.Questions)

	var toInject []risk.Category
	var skipped []string
	for _, cat := range enabled {
		if len(toInject) < budget {
			toInject = append(toInject, cat)
		} else {
			skipped = append(skipped, cat.Code)
		}
	}

	if len(toInject) == 0 {
		// 预算已满，所有分类被跳过
		return Plan{Skipped: skipped}, nil
	}

	// 按目标协议渲染 QuestionSpec
	proto := ad.Protocol()
	specs := make([]domain.QuestionSpec, len(toInject))
	for i, cat := range toInject {
		specs[i] = cat.Spec(proto)
	}

	// 一次性注入（Inject 内部校验总题数不超限）
	injected, err := ad.Inject(req, specs)
	if err != nil {
		return Plan{}, fmt.Errorf("注入问题失败：%w", err)
	}

	codes := make([]string, len(toInject))
	for i, cat := range toInject {
		codes[i] = cat.Code
	}

	return Plan{
		Request:    injected,
		Injected:   codes,
		Skipped:    skipped,
		categories: toInject,
	}, nil
}

// Resolve 解析上游响应，映射注入答案，评估触发条件，应用回填，剥离注入题。
//
// 执行流程（每个注入分类）：
//  1. 在 UpstreamAnswers.Injected 中查找注入答案；
//  2. 若缺失、格式异常（ErrMalformedAnswer）、类型不符（ErrResultMismatch）或为
//     Refusal → 按分类降级策略处理：open 视为未触发，close 视为触发并采用 HighRisk 模板，
//     标记 Degraded（ADR-0007 第 4 条）；
//  3. 正常路径：ad.ToStandard → Category.Triggered → 触发时用 HighRisk 模板；
//  4. 应用回填：ad.Render(original, targetQ, highRiskStdVal) → 覆盖调用方问题答案；
//     指向注入命名空间或不存在的目标 → 拒绝该回填，不写入（规格 §4.1 / G2）；
//  5. 多分类争用同一目标时，优先级较高者胜（categories 已按优先级降序排列）；
//  6. ad.Assemble(injectedReq, upstreamBody, overrides) 剥离注入题并返回最终响应体。
func Resolve(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, plan Plan, upstreamBody []byte) (Outcome, error) {
	// 确定向上游发送的请求（有注入用 plan.Request，否则用 original）
	wr := original
	if plan.Request != nil {
		wr = plan.Request
	}

	// 解析上游响应，分离调用方答案与注入答案
	ua, err := ad.ParseUpstream(wr, upstreamBody)
	if err != nil {
		return Outcome{}, fmt.Errorf("解析上游响应失败：%w", err)
	}

	overrides := make(map[int]adapter.Answer)
	results := make([]audit.QuestionResult, 0, len(plan.categories))

	for _, cat := range plan.categories {
		qr, shouldOverride, overrideAns := processCategory(ad, original, wr, ua, cat)
		results = append(results, qr)
		if shouldOverride {
			// 多分类争用同一目标时，优先级较高的分类先处理，其覆盖不可被后来者替换
			if _, already := overrides[overrideAns.Index]; !already {
				overrides[overrideAns.Index] = overrideAns
			}
		}
	}

	// 组装响应：剥离注入题答案，应用覆盖
	body, err := ad.Assemble(wr, upstreamBody, overrides)
	if err != nil {
		return Outcome{}, fmt.Errorf("组装响应失败：%w", err)
	}

	return Outcome{Body: body, Results: results}, nil
}

// processCategory 处理单个注入分类：从上游答案中提取注入答案，映射到标准层，
// 评估触发，准备回填覆盖。
// 返回分类结果摘要、是否应覆盖目标答案，以及覆盖答案（shouldOverride 为 false 时后者无效）。
func processCategory(
	ad adapter.ProtocolAdapter,
	original *domain.ParsedRequest,
	injectedReq *domain.ParsedRequest,
	ua *adapter.UpstreamAnswers,
	cat risk.Category,
) (qr audit.QuestionResult, shouldOverride bool, overrideAns adapter.Answer) {
	qrBase := audit.QuestionResult{Code: cat.Code, Kind: cat.Kind}

	// 评估注入答案，得到标准层结果与降级/触发标志
	result, degraded, triggered := evaluateCategory(ad, injectedReq, ua, cat)

	// 构造结果摘要
	if degraded {
		qr = qrBase
		qr.Degraded = true
		qr.Triggered = triggered // close 策略下 triggered=true
	} else {
		qr = buildNormalResult(qrBase, cat, result, triggered)
	}

	if !triggered {
		return qr, false, adapter.Answer{}
	}

	// 触发（正常触发或 close 降级）：渲染 HighRisk 模板，准备覆盖
	ans, err := renderBackfill(ad, original, cat)
	if err != nil {
		// 渲染失败（目标非法、值与问题类型不符等）：触发状态保留，但不覆盖调用方答案
		// 此类情形属于回填配置问题，不影响分类结果本身
		return qr, false, adapter.Answer{}
	}
	return qr, true, ans
}

// evaluateCategory 尝试从上游答案中提取注入分类的答案并映射到标准层，
// 返回标准层结果（可能为零值）、是否降级，以及是否触发。
// 降级时 result 可能无效，调用方应检查 degraded。
func evaluateCategory(
	ad adapter.ProtocolAdapter,
	injectedReq *domain.ParsedRequest,
	ua *adapter.UpstreamAnswers,
	cat risk.Category,
) (result domain.StandardResult, degraded, triggered bool) {
	// 1. 查找注入题答案
	injectedID := domain.InjectedID(cat.Code)
	injectedAns, found := ua.Injected[injectedID]
	if !found {
		// 注入题答案缺失
		return degradeAs(cat.Degrade)
	}

	// 2. 找注入题的 Question 对象（供 ToStandard 使用）
	injectedQ, ok := findInjectedQuestion(injectedReq, cat.Code)
	if !ok {
		// 注入题不在请求的 Questions 中（逻辑防御，PlanRequest 注入后不应发生）
		return degradeAs(cat.Degrade)
	}

	// 3. 映射到标准层；ErrMalformedAnswer 或其他映射错误 → 降级
	var err error
	result, err = ad.ToStandard(injectedReq, injectedQ, injectedAns)
	if err != nil {
		return degradeAs(cat.Degrade)
	}

	// 4. Refusal 视为该分类降级（OD-06）
	if result.Refusal != nil {
		return degradeAs(cat.Degrade)
	}

	// 5. 正常路径：按触发条件评估；ErrResultMismatch → 降级
	t, err := cat.Triggered(result)
	if err != nil {
		// ErrResultMismatch：标准层结果与分类不符
		return degradeAs(cat.Degrade)
	}
	triggered = t
	return result, false, t
}

// degradeAs 按降级策略返回 (result=零值, degraded=true, triggered=DegradeClose?true:false)。
func degradeAs(degrade risk.DegradePolicy) (domain.StandardResult, bool, bool) {
	return domain.StandardResult{}, true, degrade == risk.DegradeClose
}

// buildNormalResult 构造正常路径（非降级）的分类结果摘要。
func buildNormalResult(base audit.QuestionResult, cat risk.Category, result domain.StandardResult, triggered bool) audit.QuestionResult {
	base.SourceType = result.SourceQuestionType
	base.Triggered = triggered
	switch {
	case result.Binary != nil:
		p := result.Binary.Probability
		base.Probability = &p
	case result.Categorical != nil:
		key, _ := domain.OptionKey(result.Categorical.SelectedValue)
		for i, o := range cat.Question.Options {
			if k, err := domain.OptionKey(o.Value); err == nil && k == key {
				idx := i
				base.OptionIndex = &idx
				break
			}
		}
	case result.Ordinal != nil:
		probs, err := domain.LevelProbabilities(result.Ordinal.Probabilities, result.Ordinal.LevelCount)
		if err == nil {
			if norm, err := domain.Normalize(probs); err == nil {
				lvl := domain.Argmax(norm)
				base.Level = &lvl
			}
		}
	}
	return base
}

// renderBackfill 渲染分类的 HighRisk 回填模板，返回要覆盖的 Answer。
// 若目标不合法（注入命名空间、不存在）或渲染失败，返回错误；调用方不应写入覆盖。
func renderBackfill(ad adapter.ProtocolAdapter, original *domain.ParsedRequest, cat risk.Category) (adapter.Answer, error) {
	if cat.Backfill == nil {
		return adapter.Answer{}, fmt.Errorf("分类 %q 没有回填映射", cat.Code)
	}
	targetID := cat.Backfill.Target.ID
	if targetID == "" {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 ID 为空", cat.Code)
	}
	// 目标不得指向注入命名空间（规格 §4.1 / G2）
	if domain.IsInjectedID(targetID) {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 %q 指向注入命名空间，拒绝写入", cat.Code, targetID)
	}

	// 在原请求中找目标问题
	targetQ, ok := findTargetQuestion(original, targetID)
	if !ok {
		return adapter.Answer{}, fmt.Errorf("分类 %q 的回填目标 %q 在原请求中不存在", cat.Code, targetID)
	}

	// 把 HighRisk 模板（risk.Value）转为 domain.StandardValue
	highRiskVal := cat.Backfill.HighRisk.Standard(cat.Kind)
	ans, err := ad.Render(original, targetQ, highRiskVal)
	if err != nil {
		return adapter.Answer{}, fmt.Errorf("分类 %q 渲染 HighRisk 回填答案失败：%w", cat.Code, err)
	}
	return ans, nil
}

// findInjectedQuestion 在 req.Questions 中找注入分类 code 对应的注入题。
func findInjectedQuestion(req *domain.ParsedRequest, code string) (domain.Question, bool) {
	id := domain.InjectedID(code)
	for _, q := range req.Questions {
		if q.Injected && q.ID == id {
			return q, true
		}
	}
	return domain.Question{}, false
}

// findTargetQuestion 在 original.Questions 中找回填目标问题（非注入题）。
// 匹配规则：q.ID == targetID 且 q.Injected == false。
func findTargetQuestion(original *domain.ParsedRequest, targetID string) (domain.Question, bool) {
	for _, q := range original.Questions {
		if !q.Injected && q.ID == targetID {
			return q, true
		}
	}
	return domain.Question{}, false
}
