// Package fakeadapter 是一个合成协议（"fake"）的插件替身，用于验证 adaptertest 套件
// 本身，也供路由、注入等任务在不依赖具体协议的情况下编排测试。
//
// 合规配置（零值 Faults）通过全部检查；Faults 的每个开关制造一种违规，
// adaptertest 必须捕获。协议内容纯属合成，不对应任何真实协议。
package fakeadapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync/atomic"
	"testing/fstest"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/adapter/adaptertest"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/trace"
)

// Protocol 是合成协议的标识。
const Protocol domain.Protocol = "fake"

// Faults 的每个开关让替身违反接口契约的一个方面。
type Faults struct {
	NoBodyLimit             bool // 不限制请求体大小
	SkipTraceCheck          bool // 不校验 trace id
	AcceptInvalidJSON       bool // 非 JSON 请求被当作透传而不是拒绝
	BypassIgnoresCoverage   bool // 短路判定不看透传/fixture 覆盖
	BypassIgnoresSafeValues bool // 短路判定不看已声明的安全值
	DropPassthroughReason   bool // 透传请求不带原因码
	InjectsPassthrough      bool // 对透传请求照样注入
	InjectPrepend           bool // 注入题插在题序最前
	LeakInjected            bool // 组装后保留注入题答案
	ShuffleAnswers          bool // 调用方答案乱序
	UnstableErrors          bool // 错误体每次不同
	NonJSONErrors           bool // 错误体不是 JSON
	OverrideInjected        bool // 允许覆盖注入题与不存在的下标
	IgnoreOverrides         bool // 忽略覆盖
	SafeResponseDropsAnswer bool // 安全响应少一个答案
}

// Adapter 是合成协议插件。
type Adapter struct {
	faults Faults
	reg    *fixture.Registry
	errSeq atomic.Int64
}

var _ adapter.ProtocolAdapter = (*Adapter)(nil)

// New 创建替身。
func New(f Faults) *Adapter {
	return &Adapter{faults: f, reg: mustRegistry()}
}

func mustRegistry() *fixture.Registry {
	fsys := fstest.MapFS{}
	for _, typ := range []string{"binary", "categorical", "ordinal"} {
		for _, kind := range []string{"request", "response", "safe_response"} {
			id := fmt.Sprintf("fake.%s.%s", typ, strings.ReplaceAll(kind, "_", "-"))
			fsys[id+".json"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(`{
  "id": %q, "protocol": "fake", "questionType": %q, "kind": %q, "status": "verified",
  "provenance": {"level": "doc-derived", "sources": ["https://example.invalid/fake"], "retrievedAt": "2026-11-28"},
  "body": {}
}`, id, typ, kind))}
		}
	}
	set, err := fixture.Load(fs.FS(fsys))
	if err != nil {
		panic(err)
	}
	reg := fixture.NewRegistry()
	if err := reg.Register(set); err != nil {
		panic(err)
	}
	return reg
}

func (a *Adapter) Protocol() domain.Protocol { return Protocol }
func (a *Adapter) Path() string              { return "/v1/fake" }
func (a *Adapter) SkipKeys() []string        { return []string{"meta"} }
func (a *Adapter) Limits() adapter.Limits {
	return adapter.Limits{MaxBodyBytes: 1 << 20, MaxQuestions: 16}
}

// 合成协议的问题定义。
type qdef struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Instructions string   `json:"instructions,omitempty"`
	Options      []any    `json:"options,omitempty"`
	Levels       int      `json:"levels,omitempty"`
	Labels       []string `json:"labels,omitempty"`
}

func kindOf(typ string) domain.QuestionKind {
	switch typ {
	case "binary":
		return domain.KindBinary
	case "categorical":
		return domain.KindCategorical
	case "ordinal":
		return domain.KindOrdinal
	}
	return ""
}

func (a *Adapter) Parse(body []byte, traceID string) (*domain.ParsedRequest, error) {
	if !a.faults.SkipTraceCheck && !trace.Valid(traceID) {
		return nil, &adapter.RejectError{Kind: adapter.ErrInvalidTraceID, Detail: "trace id 非法"}
	}
	if !a.faults.NoBodyLimit && len(body) > a.Limits().MaxBodyBytes {
		return nil, &adapter.RejectError{Kind: adapter.ErrBodyTooLarge, Detail: "请求体超过上限"}
	}
	req := &domain.ParsedRequest{TraceID: traceID, Protocol: Protocol, Raw: body}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		var any1 any
		if json.Unmarshal(body, &any1) != nil {
			if a.faults.AcceptInvalidJSON {
				return a.passthrough(req, domain.ReasonUnparseable), nil
			}
			return nil, &adapter.RejectError{Kind: adapter.ErrInvalidJSON, Detail: "请求体不是合法 JSON"}
		}
		return a.passthrough(req, domain.ReasonUnparseable), nil
	}
	_ = json.Unmarshal(root["model"], &req.Model)
	if raw, ok := root["state"]; ok {
		_ = json.Unmarshal(raw, &req.Payload)
	}

	var stream bool
	_ = json.Unmarshal(root["stream"], &stream)
	var defs []qdef
	if err := json.Unmarshal(root["questions"], &defs); err != nil || len(defs) == 0 || len(defs) > a.Limits().MaxQuestions {
		return a.passthrough(req, domain.ReasonUnparseable), nil
	}

	reason := domain.RouteReason("")
	for i, d := range defs {
		q := domain.Question{ID: d.ID, Index: i, SourceType: d.Type, Kind: kindOf(d.Type), OptionCount: len(d.Options), LevelCount: d.Levels}
		req.Questions = append(req.Questions, q)
		if domain.IsInjectedID(d.ID) {
			reason = domain.ReasonUnsupportedFeature
		}
		if q.Kind == "" && reason == "" {
			reason = domain.ReasonUnknownQuestionType
		}
	}
	if stream {
		reason = domain.ReasonUnsupportedFeature
	}
	if reason != "" {
		return a.passthrough(req, reason), nil
	}
	return req, nil
}

func (a *Adapter) passthrough(req *domain.ParsedRequest, reason domain.RouteReason) *domain.ParsedRequest {
	req.Passthrough = true
	if !a.faults.DropPassthroughReason {
		req.PassthroughReason = reason
	}
	return req
}

func (a *Adapter) Coverage(sourceType string, min fixture.Level) fixture.Coverage {
	return a.reg.Coverage(string(Protocol), sourceType, min)
}

func (a *Adapter) CanBypass(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) adapter.Bypass {
	if req.Passthrough && !a.faults.BypassIgnoresCoverage {
		return adapter.Bypass{Reason: req.PassthroughReason, QuestionIndex: -1}
	}
	for _, q := range req.Questions {
		if !a.faults.BypassIgnoresCoverage {
			if q.Kind == "" || !a.Coverage(q.SourceType, min).Covered ||
				!a.reg.HasSafeResponse(string(Protocol), q.SourceType, min) {
				return adapter.Bypass{Reason: domain.ReasonUnknownQuestionType, QuestionIndex: q.Index}
			}
		}
		if !a.faults.BypassIgnoresSafeValues {
			if _, ok := safe.SafeValue(req.Protocol, q); !ok {
				return adapter.Bypass{Reason: domain.ReasonSafeValueUndeclared, QuestionIndex: q.Index}
			}
		}
	}
	return adapter.Bypass{OK: true, QuestionIndex: -1}
}

func (a *Adapter) SafeResponse(req *domain.ParsedRequest, safe adapter.SafeValues, min fixture.Level) ([]byte, error) {
	if !a.CanBypass(req, safe, min).OK {
		return nil, adapter.ErrCannotBypass
	}
	answers := make([]json.RawMessage, 0, len(req.Questions))
	for _, q := range req.Questions {
		v, _ := safe.SafeValue(req.Protocol, q)
		ans, err := a.Render(req, q, v)
		if err != nil {
			return nil, err
		}
		answers = append(answers, ans.Raw)
	}
	if a.faults.SafeResponseDropsAnswer && len(answers) > 0 {
		answers = answers[:len(answers)-1]
	}
	return marshal(map[string]any{
		"model":   req.Model,
		"answers": answers,
		"usage":   map[string]int{"input_tokens": 0, "output_tokens": 0},
	}), nil
}

func (a *Adapter) defs(req *domain.ParsedRequest) ([]qdef, map[string]json.RawMessage, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(req.Raw, &root); err != nil {
		return nil, nil, err
	}
	var defs []qdef
	if err := json.Unmarshal(root["questions"], &defs); err != nil {
		return nil, nil, err
	}
	return defs, root, nil
}

func (a *Adapter) Inject(req *domain.ParsedRequest, specs []domain.QuestionSpec) (*domain.ParsedRequest, error) {
	return a.Rewrite(req, specs, nil)
}

func (a *Adapter) Rewrite(req *domain.ParsedRequest, specs []domain.QuestionSpec, excludeCallerIndices []int) (*domain.ParsedRequest, error) {
	if req.Passthrough && !a.faults.InjectsPassthrough {
		return nil, adapter.ErrPassthrough
	}
	excluded := make(map[int]struct{}, len(excludeCallerIndices))
	for _, idx := range excludeCallerIndices {
		if idx < 0 || idx >= len(req.Questions) || req.Questions[idx].Injected {
			return nil, fmt.Errorf("被替换下标 %d 不是有效的调用方问题", idx)
		}
		excluded[idx] = struct{}{}
	}
	keptCount := len(req.Questions) - len(excluded)
	if keptCount+len(specs) > a.Limits().MaxQuestions {
		return nil, adapter.ErrBudgetExceeded
	}
	if keptCount+len(specs) == 0 {
		return nil, errors.New("重写后的请求没有任何问题")
	}
	defs, root, err := a.defs(req)
	if err != nil {
		return nil, err
	}

	var keptDefs []qdef
	for i, d := range defs {
		if _, skip := excluded[i]; skip {
			continue
		}
		keptDefs = append(keptDefs, d)
	}

	var added []qdef
	for _, sp := range specs {
		d := qdef{ID: domain.InjectedID(sp.Code), Instructions: sp.Instructions}
		switch sp.Kind {
		case domain.KindBinary:
			d.Type = "binary"
		case domain.KindCategorical:
			d.Type = "categorical"
			for _, o := range sp.Options {
				d.Options = append(d.Options, o.Value)
			}
		case domain.KindOrdinal:
			d.Type = "ordinal"
			d.Levels = len(sp.Levels)
			for _, l := range sp.Levels {
				d.Labels = append(d.Labels, l.Label)
			}
		default:
			return nil, fmt.Errorf("不支持的标准问题类型 %q", sp.Kind)
		}
		added = append(added, d)
	}

	var all []qdef
	if a.faults.InjectPrepend {
		all = append(append(all, added...), keptDefs...)
	} else {
		all = append(append(all, keptDefs...), added...)
	}
	root["questions"] = marshal(all)

	out := *req
	out.Raw = marshal(root)
	out.Questions = nil
	for i, d := range all {
		out.Questions = append(out.Questions, domain.Question{
			ID: d.ID, Index: i, SourceType: d.Type, Kind: kindOf(d.Type), Injected: domain.IsInjectedID(d.ID),
			OptionCount: len(d.Options), LevelCount: d.Levels,
		})
	}
	return &out, nil
}

type fakeAnswer struct {
	ID            string             `json:"id"`
	Type          string             `json:"type"`
	P             *float64           `json:"p,omitempty"`
	Selected      any                `json:"selected,omitempty"`
	Level         *int               `json:"level,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

func (a *Adapter) ParseUpstream(req *domain.ParsedRequest, body []byte) (*adapter.UpstreamAnswers, error) {
	var env struct {
		Answers []json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("上游响应不是合法 JSON：%w", err)
	}
	out := &adapter.UpstreamAnswers{Injected: map[string]adapter.Answer{}}
	for _, q := range req.Questions {
		if q.Index >= len(env.Answers) {
			if q.Injected {
				continue
			}
			return nil, fmt.Errorf("调用方问题 %d 缺少答案", q.Index)
		}
		var head struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(env.Answers[q.Index], &head); err != nil || head.ID != q.ID {
			return nil, fmt.Errorf("第 %d 个答案的题号与请求不符", q.Index)
		}
		ans := adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: env.Answers[q.Index]}
		if q.Injected {
			out.Injected[q.ID] = ans
		} else {
			out.Caller = append(out.Caller, ans)
		}
	}
	return out, nil
}

func (a *Adapter) ToStandard(req *domain.ParsedRequest, q domain.Question, ans adapter.Answer) (domain.StandardResult, error) {
	var fa fakeAnswer
	if err := json.Unmarshal(ans.Raw, &fa); err != nil || fa.Type != q.SourceType {
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}
	res := domain.StandardResult{
		SourceQuestionType: q.SourceType, Kind: q.Kind,
		Metadata: domain.ResultMetadata{SourceProtocol: Protocol, SourceQuestionID: q.ID},
	}
	switch q.Kind {
	case domain.KindBinary:
		if fa.P == nil || *fa.P < 0 || *fa.P > 1 {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		res.Binary = &domain.BinaryResult{Probability: *fa.P, SourceType: "binary"}
	case domain.KindCategorical:
		if fa.Selected == nil || len(fa.Probabilities) == 0 {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		res.Categorical = &domain.CategoricalResult{SelectedValue: fa.Selected, Probabilities: fa.Probabilities}
	case domain.KindOrdinal:
		if fa.Level == nil || len(fa.Probabilities) == 0 {
			return domain.StandardResult{}, adapter.ErrMalformedAnswer
		}
		// 替身只渲染独热分布，此时"等级"恰等于分布的加权期望，因此语义标记为期望值。
		res.Ordinal = &domain.OrdinalResult{
			SelectedScore: float64(*fa.Level), Probabilities: fa.Probabilities,
			LevelCount: len(fa.Probabilities), SourceScoreSemantics: domain.ScoreExpectedValue,
		}
	default:
		return domain.StandardResult{}, adapter.ErrMalformedAnswer
	}
	return res, nil
}

func (a *Adapter) Render(req *domain.ParsedRequest, q domain.Question, v domain.StandardValue) (adapter.Answer, error) {
	defs, _, err := a.defs(req)
	if err != nil {
		return adapter.Answer{}, err
	}
	if q.Index < 0 || q.Index >= len(defs) {
		return adapter.Answer{}, fmt.Errorf("题序下标 %d 不存在", q.Index)
	}
	d := defs[q.Index]
	fa := fakeAnswer{ID: d.ID, Type: d.Type}
	switch q.Kind {
	case domain.KindBinary:
		p := v.Probability
		if p < 0 || p > 1 {
			return adapter.Answer{}, fmt.Errorf("binary 概率 %v 超出 [0,1]", p)
		}
		fa.P = &p
	case domain.KindCategorical:
		found := false
		fa.Probabilities = map[string]float64{}
		for _, o := range d.Options {
			key := fmt.Sprint(o)
			if fmt.Sprint(o) == fmt.Sprint(v.Selected) {
				found = true
				fa.Probabilities[key] = 1
			} else {
				fa.Probabilities[key] = 0
			}
		}
		if !found {
			return adapter.Answer{}, fmt.Errorf("选中值 %v 不在选项内", v.Selected)
		}
		fa.Selected = v.Selected
	case domain.KindOrdinal:
		if v.Level < 0 || v.Level >= d.Levels {
			return adapter.Answer{}, fmt.Errorf("等级 %d 超出 [0,%d)", v.Level, d.Levels)
		}
		lvl := v.Level
		fa.Level = &lvl
		fa.Probabilities = map[string]float64{}
		for i := 0; i < d.Levels; i++ {
			fa.Probabilities[fmt.Sprint(i)] = 0
		}
		fa.Probabilities[fmt.Sprint(v.Level)] = 1
	default:
		return adapter.Answer{}, fmt.Errorf("未知问题类型 %q", q.SourceType)
	}
	return adapter.Answer{Index: q.Index, QuestionID: q.ID, Raw: marshal(fa)}, nil
}

func (a *Adapter) Assemble(req *domain.ParsedRequest, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	return a.AssembleReplaced(req, req, nil, upstreamBody, overrides)
}

func (a *Adapter) AssembleReplaced(original, upstream *domain.ParsedRequest, excludedCallerIndices []int, upstreamBody []byte, overrides map[int]adapter.Answer) ([]byte, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(upstreamBody, &env); err != nil {
		return nil, fmt.Errorf("上游响应不是合法 JSON：%w", err)
	}
	ua, err := a.ParseUpstream(upstream, upstreamBody)
	if err != nil {
		return nil, err
	}

	if !a.faults.OverrideInjected {
		for idx := range overrides {
			if idx < 0 || idx >= len(original.Questions) || original.Questions[idx].Injected {
				return nil, fmt.Errorf("覆盖下标 %d 不是调用方问题", idx)
			}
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

	callerQs := original.CallerQuestions()
	if len(ua.Caller) != len(callerQs)-len(excluded) {
		return nil, fmt.Errorf("上游返回的未替换调用方答案数 %d 与期望 %d 不符", len(ua.Caller), len(callerQs)-len(excluded))
	}

	answers := make([]json.RawMessage, 0, len(callerQs))
	ci := 0
	for _, q := range callerQs {
		if _, wasExcluded := excluded[q.Index]; wasExcluded {
			answers = append(answers, overrides[q.Index].Raw)
			continue
		}
		raw := ua.Caller[ci].Raw
		ci++
		if o, ok := overrides[q.Index]; ok && !a.faults.IgnoreOverrides {
			raw = o.Raw
		}
		answers = append(answers, raw)
	}
	if a.faults.ShuffleAnswers {
		for i, j := 0, len(answers)-1; i < j; i, j = i+1, j-1 {
			answers[i], answers[j] = answers[j], answers[i]
		}
	}
	if a.faults.LeakInjected {
		keys := make([]string, 0, len(ua.Injected))
		for k := range ua.Injected {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			answers = append(answers, ua.Injected[k].Raw)
		}
	}
	env["answers"] = marshal(answers)
	return marshal(env), nil
}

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
	body := marshal(map[string]any{"error": map[string]string{"code": string(kind), "message": detail}})
	if a.faults.UnstableErrors {
		body = marshal(map[string]any{"error": map[string]any{"code": string(kind), "n": a.errSeq.Add(1)}})
	}
	if a.faults.NonJSONErrors {
		body = []byte("error: " + string(kind))
	}
	return adapter.ErrorResponse{Status: status, ContentType: "application/json", Body: body}
}

func marshal(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// Cases 返回 adaptertest 套件对合成协议使用的输入。
func Cases() adaptertest.Cases {
	valid := []byte(`{"model":"m","state":{"text":"你好","meta":{"k":"v"}},"questions":[` +
		`{"id":"q1","type":"binary","instructions":"是否违规"},` +
		`{"id":"q2","type":"categorical","options":["a","b"]},` +
		`{"id":"q3","type":"ordinal","levels":3}]}`)
	return adaptertest.Cases{
		ValidRequest:          valid,
		UnknownTypeRequest:    []byte(`{"model":"m","state":"x","questions":[{"id":"q1","type":"exotic"}]}`),
		InvalidJSON:           []byte(`{not json`),
		PassthroughRequest:    []byte(`{"model":"m","state":"x","stream":true,"questions":[{"id":"q1","type":"binary"}]}`),
		PassthroughReason:     domain.ReasonUnsupportedFeature,
		ReservedPrefixRequest: []byte(`{"model":"m","state":"x","questions":[{"id":"__delens_x","type":"binary"}]}`),
		BypassableRequest:     valid,
		UpstreamResponse:      upstreamResponse,
	}
}

// upstreamResponse 为（已注入的）请求构造一个上游响应：每题一个答案，内容互不相同。
func upstreamResponse(req *domain.ParsedRequest) []byte {
	fake := New(Faults{})
	defs, _, err := fake.defs(req)
	if err != nil {
		panic(err)
	}
	answers := make([]json.RawMessage, 0, len(defs))
	for i, d := range defs {
		q := req.Questions[i]
		var v domain.StandardValue
		switch q.Kind {
		case domain.KindBinary:
			v = domain.StandardValue{Kind: q.Kind, Probability: 0.25 + 0.01*float64(i)}
		case domain.KindCategorical:
			v = domain.StandardValue{Kind: q.Kind, Selected: d.Options[len(d.Options)-1]}
		case domain.KindOrdinal:
			v = domain.StandardValue{Kind: q.Kind, Level: d.Levels - 1}
		}
		ans, err := fake.Render(req, q, v)
		if err != nil {
			panic(errors.Join(err, fmt.Errorf("题 %d", i)))
		}
		answers = append(answers, ans.Raw)
	}
	return marshal(map[string]any{
		"model":   req.Model,
		"answers": answers,
		"usage":   map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
}
