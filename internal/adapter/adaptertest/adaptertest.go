// Package adaptertest 提供所有协议插件必须通过的一致性测试套件（TASK-06）。
//
// 套件以黑盒方式驱动 adapter.ProtocolAdapter：插件通过 Cases 提供若干代表性请求，
// 套件检查接口契约（体积上限、trace id、短路条件、透传、注入与剥离、调用方答案顺序、
// 覆盖规则、错误体形状）。Check 返回按检查项命名的失败列表，因此套件自身可以用
// 故意违规的替身验证（见 fakeadapter 与 adaptertest_test.go）。
package adaptertest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// 检查项名称。
const (
	CheckBodyLimit            = "body_limit"
	CheckInvalidJSON          = "invalid_json"
	CheckTraceID              = "trace_id"
	CheckUnknownTypeNoBypass  = "unknown_type_no_bypass"
	CheckNoProfileNoBypass    = "no_profile_no_bypass"
	CheckPassthroughPreserved = "passthrough_preserved"
	CheckPassthroughNoInject  = "passthrough_no_inject"
	CheckInjectionAppended    = "injection_appended"
	CheckInjectionStripped    = "injection_stripped"
	CheckCallerOrder          = "caller_order"
	CheckOverrides            = "overrides"
	CheckErrorShape           = "error_shape"
	CheckSafeResponse         = "safe_response"
	CheckReplaceRoundTrip     = "replace_round_trip"
)

// AllChecks 列出全部检查项。
func AllChecks() []string {
	return []string{
		CheckBodyLimit, CheckInvalidJSON, CheckTraceID, CheckUnknownTypeNoBypass,
		CheckNoProfileNoBypass, CheckPassthroughPreserved, CheckPassthroughNoInject,
		CheckInjectionAppended, CheckInjectionStripped, CheckCallerOrder, CheckOverrides,
		CheckErrorShape, CheckSafeResponse, CheckReplaceRoundTrip,
	}
}

// Cases 是插件提供给套件的代表性输入。
type Cases struct {
	// ValidRequest 是合法请求：至少两个调用方问题，类型均为插件认识的类型，
	// 且不含 __delens_ 前缀的题号。
	ValidRequest []byte
	// UnknownTypeRequest 含插件不认识的问题类型。
	UnknownTypeRequest []byte
	// InvalidJSON 是无法解析为 JSON 的请求体。
	InvalidJSON []byte
	// PassthroughRequest 含插件声明不支持的特性（如流式）。
	PassthroughRequest []byte
	// PassthroughReason 是 PassthroughRequest 应得到的原因码。
	PassthroughReason domain.RouteReason
	// ReservedPrefixRequest 可选：调用方题号/name 占用了 __delens_ 前缀。
	ReservedPrefixRequest []byte
	// BypassableRequest 必填：所有问题类型都被 fixture 覆盖，用于检验安全响应的往返。
	BypassableRequest []byte
	// SafeValues 可选：为 BypassableRequest 提供已声明的安全值；缺省时按标准类型给出
	// binary=0、categorical="a"、ordinal=等级 0。
	SafeValues adapter.SafeValues
	// UpstreamResponse 构造发给上游的请求（含注入题）对应的上游响应：每个问题都有答案，
	// 调用方答案之间互不相同。
	UpstreamResponse func(req *domain.ParsedRequest) []byte
	// InjectSpecs 可选：用于注入的问题定义；缺省使用 binary、categorical、ordinal 各一。
	InjectSpecs []domain.QuestionSpec
	// MinLevel 是 fixtures.min_level，缺省为 doc-derived。
	MinLevel fixture.Level
}

// Failure 是一个检查项的失败。
type Failure struct {
	Check  string
	Detail string
}

func (f Failure) String() string { return f.Check + "：" + f.Detail }

// Report 是一次检查的完整结果。
type Report struct {
	// Executed 是实际执行过的检查项。
	Executed []string
	Failures []Failure
}

// Check 运行套件并返回全部失败；空列表表示通过。
func Check(a adapter.ProtocolAdapter, c Cases) []Failure {
	return CheckReport(a, c).Failures
}

// Run 运行套件，每个检查项一个子测试；失败映射为 t.Errorf。
func Run(t *testing.T, a adapter.ProtocolAdapter, c Cases) {
	t.Helper()
	report := CheckReport(a, c)
	byCheck := map[string][]Failure{}
	for _, f := range report.Failures {
		byCheck[f.Check] = append(byCheck[f.Check], f)
	}
	for _, name := range report.Executed {
		name := name
		t.Run(name, func(t *testing.T) {
			for _, f := range byCheck[name] {
				t.Error(f.Detail)
			}
		})
	}
}

type recorder struct {
	check string
	fails *[]Failure
}

func (r recorder) failf(format string, args ...any) {
	*r.fails = append(*r.fails, Failure{Check: r.check, Detail: fmt.Sprintf(format, args...)})
}

// CheckReport 运行套件并返回执行过的检查项与失败。插件的 panic 被记录为失败而不是中断套件。
func CheckReport(a adapter.ProtocolAdapter, c Cases) Report {
	if c.MinLevel == "" {
		c.MinLevel = fixture.LevelDocDerived
	}
	s := &suite{a: a, c: c}

	steps := []struct {
		name string
		run  func(recorder)
	}{
		{CheckBodyLimit, s.bodyLimit},
		{CheckInvalidJSON, s.invalidJSON},
		{CheckTraceID, s.traceID},
		{CheckUnknownTypeNoBypass, s.unknownTypeNoBypass},
		{CheckNoProfileNoBypass, s.noProfileNoBypass},
		{CheckPassthroughPreserved, s.passthroughPreserved},
		{CheckPassthroughNoInject, s.passthroughNoInject},
		{CheckInjectionAppended, s.injectionAppended},
		{CheckInjectionStripped, s.injectionStripped},
		{CheckCallerOrder, s.callerOrder},
		{CheckOverrides, s.overrides},
		{CheckErrorShape, s.errorShape},
		{CheckSafeResponse, s.safeResponse},
		{CheckReplaceRoundTrip, s.replaceRoundTrip},
	}

	var report Report
	for _, st := range steps {
		report.Executed = append(report.Executed, st.name)
		rec := recorder{check: st.name, fails: &report.Failures}
		func() {
			defer func() {
				if p := recover(); p != nil {
					rec.failf("插件 panic：%v", p)
				}
			}()
			st.run(rec)
		}()
	}
	return report
}

type suite struct {
	a adapter.ProtocolAdapter
	c Cases
}

const validTrace = "adaptertest-trace-1"

func (s *suite) parseValid(r recorder) *domain.ParsedRequest {
	req, err := s.a.Parse(s.c.ValidRequest, validTrace)
	if err != nil {
		r.failf("合法请求应能解析：%v", err)
		return nil
	}
	if len(req.CallerQuestions()) < 2 {
		r.failf("Cases.ValidRequest 至少应含两个调用方问题，实际 %d", len(req.CallerQuestions()))
		return nil
	}
	return req
}

func (s *suite) specs() []domain.QuestionSpec {
	if len(s.c.InjectSpecs) > 0 {
		return s.c.InjectSpecs
	}
	return []domain.QuestionSpec{
		{Code: "adaptertest_binary", Kind: domain.KindBinary, Instructions: "是否存在风险"},
		{Code: "adaptertest_categorical", Kind: domain.KindCategorical, Instructions: "选择类别",
			Options: []domain.OptionSpec{{Value: "a", Description: "类别 A"}, {Value: "b", Description: "类别 B"}}},
		{Code: "adaptertest_ordinal", Kind: domain.KindOrdinal, Instructions: "评估等级",
			Levels: []domain.LevelSpec{{Label: "低"}, {Label: "中"}, {Label: "高"}}},
	}
}

// allSafe 对任何问题都声明一个安全值。
type allSafe struct{}

func (allSafe) SafeValue(_ domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	switch q.Kind {
	case domain.KindCategorical:
		return domain.StandardValue{Kind: q.Kind, Selected: "a"}, true
	default:
		return domain.StandardValue{Kind: q.Kind}, true
	}
}

// noSafe 不声明任何安全值。
type noSafe struct{}

func (noSafe) SafeValue(domain.Protocol, domain.Question) (domain.StandardValue, bool) {
	return domain.StandardValue{}, false
}

// allBut 对除 skip 指定下标外的问题声明安全值。
type allBut struct{ skip int }

func (s allBut) SafeValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	if q.Index == s.skip {
		return domain.StandardValue{}, false
	}
	return allSafe{}.SafeValue(p, q)
}

func rejectKind(err error) (adapter.ErrorKind, bool) {
	var rej *adapter.RejectError
	if errors.As(err, &rej) {
		return rej.Kind, true
	}
	return "", false
}

func (s *suite) bodyLimit(r recorder) {
	limits := s.a.Limits()
	if limits.MaxBodyBytes <= 0 {
		r.failf("Limits().MaxBodyBytes 必须为正数，实际 %d", limits.MaxBodyBytes)
		return
	}
	if limits.MaxQuestions <= 0 {
		r.failf("Limits().MaxQuestions 必须为正数，实际 %d", limits.MaxQuestions)
	}
	if len(s.c.ValidRequest) > limits.MaxBodyBytes {
		r.failf("Cases.ValidRequest 本身就超过了体积上限")
		return
	}
	huge := bytes.Repeat([]byte(" "), limits.MaxBodyBytes+1)
	_, err := s.a.Parse(huge, validTrace)
	if kind, ok := rejectKind(err); !ok || kind != adapter.ErrBodyTooLarge {
		r.failf("超过 %d 字节的请求体应以 ErrBodyTooLarge 拒绝，实际：%v", limits.MaxBodyBytes, err)
	}
}

func (s *suite) invalidJSON(r recorder) {
	_, err := s.a.Parse(s.c.InvalidJSON, validTrace)
	if kind, ok := rejectKind(err); !ok || kind != adapter.ErrInvalidJSON {
		r.failf("非 JSON 请求体应以 ErrInvalidJSON 本地拒绝，实际：%v", err)
	}
}

func (s *suite) traceID(r recorder) {
	for _, bad := range []string{"", "bad id!", strings.Repeat("a", 65), "含中文"} {
		_, err := s.a.Parse(s.c.ValidRequest, bad)
		if kind, ok := rejectKind(err); !ok || kind != adapter.ErrInvalidTraceID {
			r.failf("非法 trace id %q 应以 ErrInvalidTraceID 拒绝，实际：%v", bad, err)
		}
	}
	req, err := s.a.Parse(s.c.ValidRequest, validTrace)
	if err != nil {
		r.failf("合法 trace id 应能解析：%v", err)
		return
	}
	if req.TraceID != validTrace {
		r.failf("ParsedRequest.TraceID = %q，期望 %q", req.TraceID, validTrace)
	}
	if req.Protocol != s.a.Protocol() {
		r.failf("ParsedRequest.Protocol = %q，期望 %q", req.Protocol, s.a.Protocol())
	}
}

func (s *suite) unknownTypeNoBypass(r recorder) {
	req, err := s.a.Parse(s.c.UnknownTypeRequest, validTrace)
	if err != nil {
		r.failf("含未知问题类型的请求应当透传而不是被拒绝：%v", err)
		return
	}
	// 即使消费方声称所有问题都有安全值，未知类型也不可短路。
	res := s.a.CanBypass(req, allSafe{}, s.c.MinLevel)
	if res.OK {
		r.failf("含未知问题类型的请求不应被判定为可短路")
	}
	if _, err := s.a.SafeResponse(req, allSafe{}, s.c.MinLevel); !errors.Is(err, adapter.ErrCannotBypass) {
		r.failf("对未知问题类型生成安全响应应返回 ErrCannotBypass，实际：%v", err)
	}
	reason := res.Reason
	if req.Passthrough {
		reason = req.PassthroughReason
	}
	if reason != domain.ReasonUnknownQuestionType {
		r.failf("未知问题类型的原因码应为 %s，实际 %q", domain.ReasonUnknownQuestionType, reason)
	}
}

func (s *suite) noProfileNoBypass(r recorder) {
	req := s.parseValid(r)
	if req == nil {
		return
	}
	res := s.a.CanBypass(req, noSafe{}, s.c.MinLevel)
	if res.OK {
		r.failf("没有已声明安全值的请求不应被判定为可短路")
	} else if res.Reason != domain.ReasonSafeValueUndeclared && res.Reason != domain.ReasonUnknownQuestionType {
		r.failf("原因码应为 %s 或 %s，实际 %q", domain.ReasonSafeValueUndeclared, domain.ReasonUnknownQuestionType, res.Reason)
	}
	if _, err := s.a.SafeResponse(req, noSafe{}, s.c.MinLevel); !errors.Is(err, adapter.ErrCannotBypass) {
		r.failf("没有已声明安全值时生成安全响应应返回 ErrCannotBypass，实际：%v", err)
	}
	// 每一个问题都必须有安全值：缺少最后一个问题的安全值时仍不可短路。
	last := req.Questions[len(req.Questions)-1].Index
	if s.a.CanBypass(req, allBut{skip: last}, s.c.MinLevel).OK {
		r.failf("只要有一个问题没有已声明的安全值，整个请求就不可短路")
	}
}

func (s *suite) passthroughPreserved(r recorder) {
	req, err := s.a.Parse(s.c.PassthroughRequest, validTrace)
	if err != nil {
		r.failf("含不支持特性的请求应当透传而不是被拒绝：%v", err)
		return
	}
	if !req.Passthrough {
		r.failf("含不支持特性的请求应标记 Passthrough")
	}
	if req.PassthroughReason != s.c.PassthroughReason {
		r.failf("透传原因码 = %q，期望 %q", req.PassthroughReason, s.c.PassthroughReason)
	}
	if !bytes.Equal(req.Raw, s.c.PassthroughRequest) {
		r.failf("透传请求的 Raw 必须与原始请求体逐字节一致")
	}
	if s.a.CanBypass(req, allSafe{}, s.c.MinLevel).OK {
		r.failf("透传请求不应被判定为可短路")
	}
	if len(s.c.ReservedPrefixRequest) > 0 {
		reserved, err := s.a.Parse(s.c.ReservedPrefixRequest, validTrace)
		switch {
		case err != nil:
			r.failf("占用 %s 前缀的请求应透传而不是被拒绝：%v", domain.InjectedPrefix, err)
		case !reserved.Passthrough || reserved.PassthroughReason != domain.ReasonUnsupportedFeature:
			r.failf("占用 %s 前缀的请求应以 %s 透传，实际 Passthrough=%v 原因 %q",
				domain.InjectedPrefix, domain.ReasonUnsupportedFeature, reserved.Passthrough, reserved.PassthroughReason)
		}
	}
}

func (s *suite) passthroughNoInject(r recorder) {
	req, err := s.a.Parse(s.c.PassthroughRequest, validTrace)
	if err != nil {
		r.failf("含不支持特性的请求应当透传：%v", err)
		return
	}
	if _, err := s.a.Inject(req, s.specs()); !errors.Is(err, adapter.ErrPassthrough) {
		r.failf("对透传请求注入应返回 ErrPassthrough，实际：%v", err)
	}
}

func (s *suite) injectionAppended(r recorder) {
	req := s.parseValid(r)
	if req == nil {
		return
	}
	origCount := len(req.Questions)
	origRaw := append([]byte(nil), req.Raw...)
	specs := s.specs()

	inj, err := s.a.Inject(req, specs)
	if err != nil {
		r.failf("注入失败：%v", err)
		return
	}
	if len(req.Questions) != origCount || !bytes.Equal(req.Raw, origRaw) {
		r.failf("Inject 不得改动入参请求")
	}
	if len(inj.Questions) != origCount+len(specs) {
		r.failf("注入后题数 = %d，期望 %d", len(inj.Questions), origCount+len(specs))
		return
	}
	for i := 0; i < origCount; i++ {
		got, want := inj.Questions[i], req.Questions[i]
		if got != want {
			r.failf("注入后第 %d 题应保持不变：%+v ≠ %+v", i, got, want)
		}
	}
	for i, sp := range specs {
		q := inj.Questions[origCount+i]
		if !q.Injected || q.ID != domain.InjectedID(sp.Code) || q.Index != origCount+i || q.Kind != sp.Kind {
			r.failf("第 %d 个注入题应追加在题序末尾并使用 %s 命名：%+v", i, domain.InjectedID(sp.Code), q)
		}
	}
	if bytes.Equal(inj.Raw, origRaw) {
		r.failf("注入后的请求体应包含注入题，但与原请求体相同")
	}
	if inj.TraceID != req.TraceID || inj.Protocol != req.Protocol || inj.Model != req.Model {
		r.failf("注入不得改动 trace id、协议与模型")
	}

	// 预算：超出总题数上限必须被拒绝。
	max := s.a.Limits().MaxQuestions
	if max > 0 && max <= 100000 {
		many := make([]domain.QuestionSpec, 0, max+1)
		for i := 0; i <= max; i++ {
			many = append(many, domain.QuestionSpec{
				Code: fmt.Sprintf("adaptertest_b%d", i), Kind: domain.KindBinary, Instructions: "x",
			})
		}
		if _, err := s.a.Inject(req, many); !errors.Is(err, adapter.ErrBudgetExceeded) {
			r.failf("注入后总题数超过 %d 应返回 ErrBudgetExceeded，实际：%v", max, err)
		}
	}
}

// injected 注入并构造上游响应；失败时记录并返回 nil。
func (s *suite) injected(r recorder) (orig, inj *domain.ParsedRequest, upstream []byte) {
	orig = s.parseValid(r)
	if orig == nil {
		return nil, nil, nil
	}
	if s.c.UpstreamResponse == nil {
		r.failf("Cases.UpstreamResponse 未提供")
		return nil, nil, nil
	}
	var err error
	inj, err = s.a.Inject(orig, s.specs())
	if err != nil {
		r.failf("注入失败：%v", err)
		return nil, nil, nil
	}
	return orig, inj, s.c.UpstreamResponse(inj)
}

func (s *suite) injectionStripped(r recorder) {
	orig, inj, upstream := s.injected(r)
	if inj == nil {
		return
	}
	out, err := s.a.Assemble(inj, upstream, nil)
	if err != nil {
		r.failf("组装失败：%v", err)
		return
	}
	for _, q := range inj.Questions {
		if q.Injected && bytes.Contains(out, []byte(q.ID)) {
			r.failf("组装后的响应仍含注入题 %s", q.ID)
		}
	}
	ua, err := s.a.ParseUpstream(orig, out)
	if err != nil {
		r.failf("组装后的响应应能按原请求解析：%v", err)
		return
	}
	if len(ua.Injected) != 0 {
		r.failf("组装后的响应不应再含注入答案，实际 %d 个", len(ua.Injected))
	}
	if want := len(orig.CallerQuestions()); len(ua.Caller) != want {
		r.failf("组装后调用方答案数 = %d，期望 %d", len(ua.Caller), want)
	}
}

func (s *suite) callerOrder(r recorder) {
	orig, inj, upstream := s.injected(r)
	if inj == nil {
		return
	}
	src, err := s.a.ParseUpstream(inj, upstream)
	if err != nil {
		r.failf("解析上游响应失败：%v", err)
		return
	}
	if len(src.Injected) != len(s.specs()) {
		r.failf("ParseUpstream 应分离出 %d 个注入答案，实际 %d", len(s.specs()), len(src.Injected))
	}
	out, err := s.a.Assemble(inj, upstream, nil)
	if err != nil {
		r.failf("组装失败：%v", err)
		return
	}
	got, err := s.a.ParseUpstream(orig, out)
	if err != nil {
		r.failf("组装后的响应应能按原请求解析：%v", err)
		return
	}
	if len(got.Caller) != len(src.Caller) {
		r.failf("调用方答案数 = %d，期望 %d", len(got.Caller), len(src.Caller))
		return
	}
	for i := range src.Caller {
		if got.Caller[i].Index != i || got.Caller[i].QuestionID != orig.CallerQuestions()[i].ID {
			r.failf("第 %d 个答案的题序/题号应为 %d/%q，实际 %d/%q",
				i, i, orig.CallerQuestions()[i].ID, got.Caller[i].Index, got.Caller[i].QuestionID)
		}
		if !jsonEqual(got.Caller[i].Raw, src.Caller[i].Raw) {
			r.failf("第 %d 个调用方答案与上游答案不一致：%s ≠ %s", i, got.Caller[i].Raw, src.Caller[i].Raw)
		}
	}
}

func (s *suite) overrides(r recorder) {
	orig, inj, upstream := s.injected(r)
	if inj == nil {
		return
	}
	src, err := s.a.ParseUpstream(inj, upstream)
	if err != nil {
		r.failf("解析上游响应失败：%v", err)
		return
	}
	target := orig.CallerQuestions()[0]
	for _, q := range orig.CallerQuestions() {
		if q.Kind == domain.KindBinary {
			target = q
			break
		}
	}
	value, ok := differentValue(s.a, inj, target, src.Caller[target.Index])
	if !ok {
		r.failf("无法为题 %d 构造覆盖值（ToStandard 失败）", target.Index)
		return
	}
	rendered, err := s.a.Render(inj, target, value)
	if err != nil {
		r.failf("Render 失败：%v", err)
		return
	}

	out, err := s.a.Assemble(inj, upstream, map[int]adapter.Answer{target.Index: rendered})
	if err != nil {
		r.failf("带覆盖的组装失败：%v", err)
		return
	}
	got, err := s.a.ParseUpstream(orig, out)
	if err != nil {
		r.failf("组装后的响应应能按原请求解析：%v", err)
		return
	}
	for i := range got.Caller {
		want := src.Caller[i].Raw
		if i == target.Index {
			want = rendered.Raw
		}
		if !jsonEqual(got.Caller[i].Raw, want) {
			r.failf("覆盖后第 %d 个答案不符：%s ≠ %s（仅目标题应被覆盖，其余逐字不变）", i, got.Caller[i].Raw, want)
		}
	}

	// 覆盖只能作用于调用方题：注入题与不存在的下标必须被拒绝。
	for _, bad := range []int{len(orig.Questions), len(inj.Questions), -1} {
		if _, err := s.a.Assemble(inj, upstream, map[int]adapter.Answer{bad: rendered}); err == nil {
			r.failf("覆盖注入题或不存在的下标 %d 应返回错误", bad)
		}
	}
}

func (s *suite) replaceRoundTrip(r recorder) {
	orig := s.parseValid(r)
	if orig == nil {
		return
	}
	callerQs := orig.CallerQuestions()
	if len(callerQs) < 2 {
		return
	}
	target := callerQs[0]
	specs := s.specs()
	rewritten, err := s.a.Rewrite(orig, specs, []int{target.Index})
	if err != nil {
		r.failf("Rewrite 失败：%v", err)
		return
	}
	if len(rewritten.CallerQuestions()) != len(callerQs)-1 {
		r.failf("Rewrite 后剩余调用方题数 = %d，期望 %d", len(rewritten.CallerQuestions()), len(callerQs)-1)
		return
	}
	if s.c.UpstreamResponse == nil {
		return
	}
	upstream := s.c.UpstreamResponse(rewritten)
	if _, err := s.a.AssembleReplaced(orig, rewritten, []int{target.Index}, upstream, map[int]adapter.Answer{}); err == nil {
		r.failf("缺少被替换调用方题的合成答案时 AssembleReplaced 应返回错误")
	}
	var safe adapter.SafeValues = allSafe{}
	if s.c.SafeValues != nil {
		safe = s.c.SafeValues
	}
	val, ok := safe.SafeValue(orig.Protocol, target)
	if !ok {
		return
	}
	syn, err := s.a.Render(orig, target, val)
	if err != nil {
		r.failf("渲染被替换题合成答案失败：%v", err)
		return
	}
	out, err := s.a.AssembleReplaced(orig, rewritten, []int{target.Index}, upstream, map[int]adapter.Answer{target.Index: syn})
	if err != nil {
		r.failf("AssembleReplaced 失败：%v", err)
		return
	}
	for _, q := range rewritten.Questions {
		if q.Injected && bytes.Contains(out, []byte(q.ID)) {
			r.failf("AssembleReplaced 响应仍含注入题 %s", q.ID)
		}
	}
	got, err := s.a.ParseUpstream(orig, out)
	if err != nil {
		r.failf("AssembleReplaced 输出应能按原请求解析：%v", err)
		return
	}
	if len(got.Caller) != len(callerQs) {
		r.failf("AssembleReplaced 后调用方答案数 = %d，期望 %d", len(got.Caller), len(callerQs))
		return
	}
	if !jsonEqual(got.Caller[target.Index].Raw, syn.Raw) {
		r.failf("被替换题 %d 的合成答案未还原到原位置", target.Index)
	}
	// 校验未替换调用方题的题号与答案内容原样保留、顺序不变
	src, err := s.a.ParseUpstream(rewritten, upstream)
	if err != nil {
		r.failf("解析替换后的上游响应失败：%v", err)
		return
	}
	ci := 0
	for i, q := range callerQs {
		if q.Index == target.Index {
			continue
		}
		if got.Caller[i].QuestionID != q.ID {
			r.failf("未替换题 %d 题号不符：%q ≠ %q", i, got.Caller[i].QuestionID, q.ID)
		}
		if ci < len(src.Caller) && !jsonEqual(got.Caller[i].Raw, src.Caller[ci].Raw) {
			r.failf("未替换题 %d 答案未原样保留", i)
		}
		ci++
	}
}

// differentValue 基于当前答案构造一个与之不同（尽量）的标准值。
func differentValue(a adapter.ProtocolAdapter, req *domain.ParsedRequest, q domain.Question, cur adapter.Answer) (domain.StandardValue, bool) {
	std, err := a.ToStandard(req, q, cur)
	if err != nil {
		return domain.StandardValue{}, false
	}
	switch {
	case std.Binary != nil:
		p := 0.0
		if std.Binary.Probability == 0 {
			p = 1
		}
		return domain.StandardValue{Kind: domain.KindBinary, Probability: p}, true
	case std.Categorical != nil:
		return domain.StandardValue{Kind: domain.KindCategorical, Selected: std.Categorical.SelectedValue}, true
	case std.Ordinal != nil:
		return domain.StandardValue{Kind: domain.KindOrdinal, Level: int(std.Ordinal.SelectedScore)}, true
	}
	return domain.StandardValue{}, false
}

func (s *suite) errorShape(r recorder) {
	for _, kind := range adapter.AllErrorKinds() {
		first := s.a.ErrorResponse(kind, "adaptertest")
		second := s.a.ErrorResponse(kind, "adaptertest")
		if !reflect.DeepEqual(first, second) {
			r.failf("%s：同一输入两次生成的错误响应不一致", kind)
		}
		if !json.Valid(first.Body) {
			r.failf("%s：错误体必须是合法 JSON", kind)
		}
		if !strings.Contains(strings.ToLower(first.ContentType), "json") {
			r.failf("%s：Content-Type 应为 JSON，实际 %q", kind, first.ContentType)
		}
		if first.Status < 400 || first.Status > 599 {
			r.failf("%s：状态码应在 400–599，实际 %d", kind, first.Status)
		}
		switch kind {
		case adapter.ErrBodyTooLarge:
			if first.Status != 413 {
				r.failf("%s：状态码应为 413，实际 %d", kind, first.Status)
			}
		case adapter.ErrNotReady:
			if first.Status != 503 {
				r.failf("%s：状态码应为 503，实际 %d", kind, first.Status)
			}
		case adapter.ErrUpstreamFailure, adapter.ErrInternal:
			if first.Status < 500 {
				r.failf("%s：状态码应为 5xx，实际 %d", kind, first.Status)
			}
		default:
			if first.Status >= 500 {
				r.failf("%s：状态码应为 4xx，实际 %d", kind, first.Status)
			}
		}
	}
}

func (s *suite) safeResponse(r recorder) {
	if len(s.c.BypassableRequest) == 0 {
		r.failf("Cases.BypassableRequest 必须提供：插件至少要有一个被 fixture 覆盖、可短路的请求")
		return
	}
	req, err := s.a.Parse(s.c.BypassableRequest, validTrace)
	if err != nil {
		r.failf("Cases.BypassableRequest 应能解析：%v", err)
		return
	}
	var safe adapter.SafeValues = allSafe{}
	if s.c.SafeValues != nil {
		safe = s.c.SafeValues
	}
	if res := s.a.CanBypass(req, safe, s.c.MinLevel); !res.OK {
		r.failf("Cases.BypassableRequest 应满足全部短路条件，原因 %q（问题 %d）", res.Reason, res.QuestionIndex)
		return
	}
	body, err := s.a.SafeResponse(req, safe, s.c.MinLevel)
	if err != nil {
		r.failf("生成安全响应失败：%v", err)
		return
	}
	if !json.Valid(body) {
		r.failf("安全响应必须是合法 JSON")
		return
	}
	ua, err := s.a.ParseUpstream(req, body)
	if err != nil {
		r.failf("安全响应应能按请求解析：%v", err)
		return
	}
	if len(ua.Injected) != 0 {
		r.failf("安全响应不应含注入答案")
	}
	if len(ua.Caller) != len(req.Questions) {
		r.failf("安全响应答案数 = %d，期望 %d（按请求原序，每题一个）", len(ua.Caller), len(req.Questions))
		return
	}
	for i, q := range req.Questions {
		want, _ := safe.SafeValue(req.Protocol, q)
		std, err := s.a.ToStandard(req, q, ua.Caller[i])
		if err != nil {
			r.failf("安全响应第 %d 题无法映射到标准层：%v", i, err)
			continue
		}
		if msg := compareSafe(want, std); msg != "" {
			r.failf("安全响应第 %d 题与已声明的安全值不符：%s", i, msg)
		}
	}
}

func compareSafe(want domain.StandardValue, got domain.StandardResult) string {
	switch want.Kind {
	case domain.KindBinary:
		if got.Binary == nil || got.Binary.Probability != want.Probability {
			return "binary 概率不一致"
		}
	case domain.KindCategorical:
		if got.Categorical == nil || fmt.Sprint(got.Categorical.SelectedValue) != fmt.Sprint(want.Selected) {
			return "categorical 选中值不一致"
		}
	case domain.KindOrdinal:
		if got.Ordinal == nil || int(got.Ordinal.SelectedScore) != want.Level {
			return "ordinal 等级不一致"
		}
	}
	return ""
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
