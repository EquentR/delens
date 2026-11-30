package systemone

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// Inject 把 specs 渲染为 System One 问题并按顺序追加到题号表末尾，题号为 __delens_<code>。
// 请求的其余内容（顶层字段、调用方题目）保持原样。返回的请求带有 Injected 标记，
// 其 Raw 因占用保留前缀不能再经 Parse。
func (a *Adapter) Inject(req *domain.ParsedRequest, specs []domain.QuestionSpec) (*domain.ParsedRequest, error) {
	return a.Rewrite(req, specs, nil)
}

// Rewrite 构造替换模式的上游请求：跳过 excludeCallerIndices 指定的调用方原题下标，
// 保留其余调用方原题，并把 specs 追加到题号表末尾。
func (a *Adapter) Rewrite(req *domain.ParsedRequest, specs []domain.QuestionSpec, excludeCallerIndices []int) (*domain.ParsedRequest, error) {
	if req.Passthrough {
		return nil, adapter.ErrPassthrough
	}
	excluded := make(map[int]struct{}, len(excludeCallerIndices))
	for _, idx := range excludeCallerIndices {
		if idx < 0 || idx >= len(req.Questions) || req.Questions[idx].Injected {
			return nil, fmt.Errorf("被替换的下标 %d 不是有效的调用方问题", idx)
		}
		excluded[idx] = struct{}{}
	}
	keptCount := len(req.Questions) - len(excluded)
	if keptCount+len(specs) > MaxQuestions {
		return nil, adapter.ErrBudgetExceeded
	}
	if keptCount+len(specs) == 0 {
		return nil, errors.New("重写后的请求没有任何问题")
	}

	top, err := orderedFields(req.Raw)
	if err != nil {
		return nil, fmt.Errorf("请求体不是 JSON 对象：%w", err)
	}
	qIdx := -1
	for i, f := range top {
		if f.Key == "questions" {
			qIdx = i
			break
		}
	}
	if qIdx < 0 {
		return nil, errors.New("请求体缺少 questions")
	}
	existing, err := orderedFields(top[qIdx].Raw)
	if err != nil {
		return nil, fmt.Errorf("questions 不是 JSON 对象：%w", err)
	}
	if len(excluded) > 0 && len(existing) != len(req.Questions) {
		return nil, errors.New("请求体题目数与解析结果不一致")
	}

	taken := make(map[string]struct{}, keptCount+len(specs))
	items := make([]kv, 0, keptCount+len(specs))
	keptQuestions := make([]domain.Question, 0, keptCount+len(specs))
	for i, f := range existing {
		if _, skip := excluded[i]; skip {
			continue
		}
		taken[f.Key] = struct{}{}
		items = append(items, kv{f.Key, f.Raw})
		if i < len(req.Questions) {
			q := req.Questions[i]
			q.Index = len(keptQuestions)
			keptQuestions = append(keptQuestions, q)
		}
	}
	for _, sp := range specs {
		if sp.Code == "" {
			return nil, errors.New("注入题的分类 code 不能为空")
		}
		id := domain.InjectedID(sp.Code)
		if _, dup := taken[id]; dup {
			return nil, fmt.Errorf("题号 %s 已存在", id)
		}
		taken[id] = struct{}{}

		sourceType, raw, err := renderSpec(sp)
		if err != nil {
			return nil, fmt.Errorf("分类 %q：%w", sp.Code, err)
		}
		items = append(items, kv{id, raw})
		keptQuestions = append(keptQuestions, domain.Question{
			ID: id, Index: len(keptQuestions),
			SourceType: sourceType, Kind: sp.Kind, Injected: true,
		})
	}

	topItems := make([]kv, 0, len(top))
	for i, f := range top {
		if i == qIdx {
			topItems = append(topItems, kv{f.Key, encodeObject(items)})
		} else {
			topItems = append(topItems, kv{f.Key, f.Raw})
		}
	}

	out := *req
	out.Raw = encodeObject(topItems)
	out.Questions = keptQuestions
	return &out, nil
}

// renderSpec 把协议无关的问题定义渲染为 System One 题目。范围与 Parse 接受的已核实子集一致：
// choice 选项 1–255 个，score 等级 2–10 个（I-04）。
func renderSpec(sp domain.QuestionSpec) (sourceType string, raw json.RawMessage, err error) {
	instr := func() []kv {
		if sp.Instructions == "" {
			return nil
		}
		return []kv{{"instructions", marshal(sp.Instructions)}}
	}
	switch sp.Kind {
	case domain.KindBinary:
		items := append([]kv{{"type", marshal(typeNoul)}}, instr()...)
		return typeNoul, encodeObject(items), nil

	case domain.KindCategorical:
		if len(sp.Options) < 1 || len(sp.Options) > maxChoices {
			return "", nil, fmt.Errorf("选项数 %d 超出范围 1–%d", len(sp.Options), maxChoices)
		}
		seen := make(map[string]struct{}, len(sp.Options))
		criteria := make([]kv, 0, len(sp.Options))
		for _, o := range sp.Options {
			key, ok := choiceKey(o.Value)
			if !ok {
				return "", nil, fmt.Errorf("选项值类型 %T 不受支持（仅 string 与 bool）", o.Value)
			}
			if _, dup := seen[key]; dup {
				return "", nil, fmt.Errorf("选项键 %q 序列化后重复", key)
			}
			seen[key] = struct{}{}
			desc := o.Description
			if desc == "" {
				desc = key // 没有描述的选项按选项名本身理解
			}
			criteria = append(criteria, kv{key, marshal(desc)})
		}
		items := append([]kv{{"type", marshal(typeChoice)}}, instr()...)
		items = append(items, kv{"criteria", encodeObject(criteria)})
		return typeChoice, encodeObject(items), nil

	case domain.KindOrdinal:
		if len(sp.Levels) < minScoreLevels || len(sp.Levels) > maxScoreLevels {
			return "", nil, fmt.Errorf("等级数 %d 超出已核实范围 %d–%d（I-04）", len(sp.Levels), minScoreLevels, maxScoreLevels)
		}
		levels := make([]json.RawMessage, 0, len(sp.Levels))
		for _, l := range sp.Levels {
			text := l.Label
			if l.Description != "" {
				text += "：" + l.Description
			}
			levels = append(levels, marshal(text))
		}
		items := append([]kv{{"type", marshal(typeScore)}}, instr()...)
		items = append(items, kv{"criteria", marshal(levels)})
		return typeScore, encodeObject(items), nil
	}
	return "", nil, fmt.Errorf("不支持的标准问题类型 %q", sp.Kind)
}

// upstreamEnvelope 是解析后的上游响应：保留顶层字段的原始值与顺序。
type upstreamEnvelope struct {
	top     []field
	ansIdx  int
	answers map[string]json.RawMessage
}

// parseEnvelope 解析上游响应。重复键会让 DeLens 与调用方看到不同的答案，因此一律拒绝。
func parseEnvelope(body []byte) (*upstreamEnvelope, error) {
	if !json.Valid(body) {
		return nil, errors.New("上游响应不是合法 JSON")
	}
	if hasDuplicateKeys(body) {
		return nil, errors.New("上游响应含重复键")
	}
	top, err := orderedFields(body)
	if err != nil {
		return nil, fmt.Errorf("上游响应不是 JSON 对象：%w", err)
	}
	env := &upstreamEnvelope{top: top, ansIdx: -1}
	for i, f := range top {
		if f.Key == "answers" {
			env.ansIdx = i
		}
	}
	if env.ansIdx < 0 {
		return nil, errors.New("上游响应缺少 answers")
	}
	fields, err := orderedFields(top[env.ansIdx].Raw)
	if err != nil {
		return nil, fmt.Errorf("上游响应的 answers 不是对象：%w", err)
	}
	env.answers = make(map[string]json.RawMessage, len(fields))
	for _, f := range fields {
		env.answers[f.Key] = f.Raw
	}
	return env, nil
}

// ParseUpstream 按请求的题序分离调用方答案与注入答案。调用方答案缺失返回错误；
// 注入答案缺失不算错误（由调用方按分类策略处理）。
func (a *Adapter) ParseUpstream(req *domain.ParsedRequest, body []byte) (*adapter.UpstreamAnswers, error) {
	env, err := parseEnvelope(body)
	if err != nil {
		return nil, err
	}
	out := &adapter.UpstreamAnswers{Injected: map[string]adapter.Answer{}}
	for _, q := range req.Questions {
		raw, ok := env.answers[q.ID]
		if !ok {
			if q.Injected {
				continue
			}
			return nil, fmt.Errorf("上游响应缺少调用方问题 %d 的答案", q.Index)
		}
		ans := adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: raw}
		if q.Injected {
			out.Injected[q.ID] = ans
		} else {
			out.Caller = append(out.Caller, ans)
		}
	}
	return out, nil
}

// Assemble 组装返回给调用方的响应：answers 只含调用方问题，按请求原序、原题号；
// 注入题答案（包括上游多返回的未请求答案）全部剥离；其余顶层字段（model、usage 等）原样保留。
// overrides 的键是题序下标，只能覆盖调用方问题。
func (a *Adapter) Assemble(req *domain.ParsedRequest, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	return a.AssembleReplaced(req, req, nil, upstreamBody, overrides)
}

// AssembleReplaced 按调用方原请求 original 的题序组装最终响应：被替换的原题必须由 overrides 提供，
// 未替换的原题从 upstreamBody 取出（允许被 overrides 覆盖），注入题答案全部剥离。
func (a *Adapter) AssembleReplaced(original, _ *domain.ParsedRequest, excludedCallerIndices []int, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	for idx := range overrides {
		if idx < 0 || idx >= len(original.Questions) || original.Questions[idx].Injected {
			return nil, fmt.Errorf("覆盖下标 %d 不是调用方问题", idx)
		}
	}
	excluded := make(map[int]struct{}, len(excludedCallerIndices))
	for _, idx := range excludedCallerIndices {
		if idx < 0 || idx >= len(original.Questions) || original.Questions[idx].Injected {
			return nil, fmt.Errorf("被替换下标 %d 不是调用方问题", idx)
		}
		if _, ok := overrides[idx]; !ok {
			return nil, fmt.Errorf("被替换的调用方问题 %d 缺少合成答案", idx)
		}
		excluded[idx] = struct{}{}
	}
	env, err := parseEnvelope(upstreamBody)
	if err != nil {
		return nil, err
	}

	items := make([]kv, 0, len(original.Questions))
	for _, q := range original.Questions {
		if q.Injected {
			continue
		}
		if o, over := overrides[q.Index]; over {
			items = append(items, kv{q.ID, o.Raw})
			continue
		}
		if _, wasExcluded := excluded[q.Index]; wasExcluded {
			return nil, fmt.Errorf("被替换的调用方问题 %d 缺少合成答案", q.Index)
		}
		raw, ok := env.answers[q.ID]
		if !ok {
			return nil, fmt.Errorf("上游响应缺少调用方问题 %d 的答案", q.Index)
		}
		items = append(items, kv{q.ID, raw})
	}

	top := make([]kv, 0, len(env.top))
	for i, f := range env.top {
		if i == env.ansIdx {
			top = append(top, kv{f.Key, encodeObject(items)})
		} else {
			top = append(top, kv{f.Key, f.Raw})
		}
	}
	return encodeObject(top), nil
}

// 默认的本地错误说明。
var defaultDetail = map[adapter.ErrorKind]string{
	adapter.ErrBodyTooLarge:         "请求体超过上限",
	adapter.ErrInvalidJSON:          "请求体不是合法 JSON",
	adapter.ErrInvalidTraceID:       "trace id 不合法",
	adapter.ErrMethodNotAllowed:     "不支持的请求方法",
	adapter.ErrUnsupportedMediaType: "不支持的内容类型",
	adapter.ErrNotReady:             "服务尚未就绪",
	adapter.ErrUpstreamFailure:      "决策上游失败",
	adapter.ErrInternal:             "内部错误",
}

// ErrorResponse 生成本地错误响应：状态码按错误种类，体为 {"detail": "<说明>"}。
//
// 形状取自 TypeSafe OpenAPI 的 HTTPBadRequestError（detail 为字符串）。OpenAPI 只列出
// 400 与 422，其余状态码（413、405、415、5xx）的上游错误体未核实（信息缺口 I-01，对应
// pending 的错误体 fixture），此处沿用同一形状，不承诺字节级兼容。
func (a *Adapter) ErrorResponse(kind adapter.ErrorKind, detail string) adapter.ErrorResponse {
	status := 400
	switch kind {
	case adapter.ErrBodyTooLarge:
		status = 413
	case adapter.ErrMethodNotAllowed:
		status = 405
	case adapter.ErrUnsupportedMediaType:
		status = 415
	case adapter.ErrNotReady:
		status = 503
	case adapter.ErrUpstreamFailure:
		status = 502
	case adapter.ErrInternal:
		status = 500
	}
	if detail == "" {
		detail = defaultDetail[kind]
		if detail == "" {
			detail = "请求失败（" + strconv.Quote(string(kind)) + "）"
		}
	}
	return adapter.ErrorResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        encodeObject([]kv{{"detail", marshal(detail)}}),
	}
}
