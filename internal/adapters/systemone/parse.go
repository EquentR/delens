package systemone

import (
	"bytes"
	"encoding/json"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// verdict 累积对请求的透传判定：多个问题同时出现时保留优先级最高的原因码。
// 优先级：结构无效（UNPARSEABLE）> 不支持特性（UNSUPPORTED_FEATURE）> 未知类型（UNKNOWN_QUESTION_TYPE）。
type verdict struct {
	reason domain.RouteReason
}

func (v *verdict) note(r domain.RouteReason) {
	if adapter.PassthroughSeverity(r) > adapter.PassthroughSeverity(v.reason) {
		v.reason = r
	}
}

// Parse 解析 System One 请求。
//
// 只有无法转发的情形才返回 *adapter.RejectError（trace id 非法、体积超限、不是 JSON）；
// 其余——结构无效、重复键、大小写错误、含 box/图片/流式、题数超限、score 等级数超出
// 已核实范围、未知类型、占用保留前缀——都返回带原因码的透传请求，由上游返回原生错误。
func (a *Adapter) Parse(body []byte, traceID string) (*domain.ParsedRequest, error) {
	if !trace.Valid(traceID) {
		return nil, &adapter.RejectError{Kind: adapter.ErrInvalidTraceID, Detail: "trace id 不合法"}
	}
	if len(body) > MaxBodyBytes {
		return nil, &adapter.RejectError{Kind: adapter.ErrBodyTooLarge, Detail: "请求体超过上限"}
	}
	req := &domain.ParsedRequest{TraceID: traceID, Protocol: Protocol, Raw: body}

	if !json.Valid(body) {
		if looksMultipart(body) {
			// multipart 请求携带图片，不在支持范围内：原样透传。
			// Parse 看不到 Content-Type，这里按请求体起始的边界行与 Content-Disposition 识别。
			return passthrough(req, domain.ReasonUnsupportedFeature), nil
		}
		return nil, &adapter.RejectError{Kind: adapter.ErrInvalidJSON, Detail: "请求体不是合法 JSON"}
	}

	var v verdict
	if hasDuplicateKeys(body) {
		v.note(domain.ReasonUnparseable)
	}

	top, err := orderedFields(body)
	if err != nil {
		// 合法 JSON，但顶层不是对象。
		return passthrough(req, domain.ReasonUnparseable), nil
	}

	var hasModel, hasState, hasQuestions bool
	for _, f := range top {
		switch f.Key {
		case "model":
			hasModel = true
			if json.Unmarshal(f.Raw, &req.Model) != nil {
				v.note(domain.ReasonUnparseable)
			}
		case "state":
			hasState = true
			if c := firstByte(f.Raw); c == '"' || c == '{' || c == '[' {
				// 尽力解码，供规则匹配使用；即便请求最终透传也保留。
				_ = json.Unmarshal(f.Raw, &req.Payload)
			} else {
				v.note(domain.ReasonUnparseable)
			}
		case "stream":
			var stream bool
			if json.Unmarshal(f.Raw, &stream) != nil {
				v.note(domain.ReasonUnparseable)
			} else if stream {
				v.note(domain.ReasonUnsupportedFeature)
			}
		case "questions":
			hasQuestions = true
			a.parseQuestions(req, f.Raw, &v)
		case "assets":
			v.note(domain.ReasonUnsupportedFeature) // 图片资源
		default:
			if foldsToOneOf(f.Key, "model", "state", "stream", "questions", "assets") {
				v.note(domain.ReasonUnparseable)
			} else {
				v.note(domain.ReasonUnsupportedFeature) // 超出已核实子集的顶层字段
			}
		}
	}
	if !hasModel || !hasState || !hasQuestions {
		v.note(domain.ReasonUnparseable)
	}

	if v.reason != "" {
		return passthrough(req, v.reason), nil
	}
	return req, nil
}

func passthrough(req *domain.ParsedRequest, reason domain.RouteReason) *domain.ParsedRequest {
	req.Passthrough = true
	req.PassthroughReason = reason
	return req
}

func firstByte(raw []byte) byte {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return 0
	}
	return raw[0]
}

// looksMultipart 判断请求体是否形如 multipart/form-data：以 "--边界" 开头并含 Content-Disposition。
func looksMultipart(body []byte) bool {
	if !bytes.HasPrefix(body, []byte("--")) {
		return false
	}
	head := body
	if len(head) > 1024 {
		head = head[:1024]
	}
	return bytes.Contains(bytes.ToLower(head), []byte("content-disposition:"))
}

// parseQuestions 解析题号表，按书写顺序追加问题并累积透传判定。
func (a *Adapter) parseQuestions(req *domain.ParsedRequest, raw json.RawMessage, v *verdict) {
	fields, err := orderedFields(raw)
	if err != nil || len(fields) == 0 {
		v.note(domain.ReasonUnparseable) // 必须是非空对象
		return
	}
	if len(fields) > MaxQuestions {
		v.note(domain.ReasonUnsupportedFeature) // 超出已核实的题数上限
	}
	for i, f := range fields {
		q := domain.Question{ID: f.Key, Index: i}
		if domain.IsInjectedID(f.Key) {
			v.note(domain.ReasonUnsupportedFeature) // 占用注入命名空间（ADR-0007 第 3 条）
		}
		q.SourceType, q.OptionCount, q.LevelCount = a.parseQuestion(f.Raw, v)
		q.Kind = kindOf(q.SourceType)
		req.Questions = append(req.Questions, q)
	}
}

// parseQuestion 校验单个问题对象并返回其协议类型及选项/等级数量（无法确定时为空串/0）。
func (a *Adapter) parseQuestion(raw json.RawMessage, v *verdict) (sourceType string, optCount, lvlCount int) {
	fields, err := orderedFields(raw)
	if err != nil {
		v.note(domain.ReasonUnparseable)
		return "", 0, 0
	}
	var (
		typeRaw, instructions, criteria json.RawMessage
		hasType                         bool
	)
	for _, f := range fields {
		switch f.Key {
		case "type":
			hasType, typeRaw = true, f.Raw
		case "instructions":
			instructions = f.Raw
		case "criteria":
			criteria = f.Raw
		case "image", "images":
			v.note(domain.ReasonUnsupportedFeature) // 图片
		default:
			if foldsToOneOf(f.Key, "type", "instructions", "criteria", "image", "images") {
				v.note(domain.ReasonUnparseable)
			} else {
				v.note(domain.ReasonUnsupportedFeature)
			}
		}
	}
	if !hasType || json.Unmarshal(typeRaw, &sourceType) != nil {
		v.note(domain.ReasonUnparseable)
		return "", 0, 0
	}

	switch sourceType {
	case typeNoul, typeChoice, typeScore:
		v.note(checkInstructions(instructions))
		switch sourceType {
		case typeNoul:
			v.note(checkNoulCriteria(criteria))
		case typeChoice:
			r, n := checkChoiceCriteria(criteria)
			v.note(r)
			optCount = n
		case typeScore:
			r, n := checkScoreCriteria(criteria)
			v.note(r)
			lvlCount = n
		}
	case typeBox:
		v.note(domain.ReasonUnsupportedFeature) // 图像定位题：需要图片能力
	default:
		v.note(domain.ReasonUnknownQuestionType)
	}
	return sourceType, optCount, lvlCount
}

// descriptionVerdict 判断一段描述文本的取值：已核实的只有字符串；null、对象、数组在 TypeSafe
// 中合法但未在其他决策上游核实，视为不支持；其余类型视为结构无效。
func descriptionVerdict(raw json.RawMessage) domain.RouteReason {
	switch c := firstByte(raw); {
	case c == '"':
		return ""
	case c == '{', c == '[', bytes.Equal(bytes.TrimSpace(raw), []byte("null")):
		return domain.ReasonUnsupportedFeature
	}
	return domain.ReasonUnparseable
}

func checkInstructions(raw json.RawMessage) domain.RouteReason {
	if raw == nil { // 可省略
		return ""
	}
	return descriptionVerdict(raw)
}

func checkNoulCriteria(raw json.RawMessage) domain.RouteReason {
	if raw == nil { // 可省略
		return ""
	}
	fields, err := orderedFields(raw)
	if err != nil {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return domain.ReasonUnsupportedFeature
		}
		return domain.ReasonUnparseable
	}
	var r verdict
	for _, f := range fields {
		if f.Key != "true" && f.Key != "false" {
			r.note(domain.ReasonUnsupportedFeature)
			continue
		}
		r.note(descriptionVerdict(f.Raw))
	}
	return r.reason
}

func checkChoiceCriteria(raw json.RawMessage) (domain.RouteReason, int) {
	fields, err := orderedFields(raw)
	if raw == nil || err != nil || len(fields) == 0 || len(fields) > maxChoices {
		return domain.ReasonUnparseable, 0
	}
	var r verdict
	for _, f := range fields {
		r.note(descriptionVerdict(f.Raw))
	}
	return r.reason, len(fields)
}

func checkScoreCriteria(raw json.RawMessage) (domain.RouteReason, int) {
	if firstByte(raw) != '[' {
		return domain.ReasonUnparseable, 0
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return domain.ReasonUnparseable, 0
	}
	var r verdict
	if len(items) < minScoreLevels || len(items) > maxScoreLevels {
		// 信息缺口 I-04：等级数范围三处不一致，只对共同子集 2–10 声明已核实。
		r.note(domain.ReasonUnsupportedFeature)
	}
	for _, it := range items {
		if firstByte(it) == '"' {
			continue
		}
		if c := firstByte(it); c == '{' || c == '[' {
			r.note(domain.ReasonUnsupportedFeature)
		} else {
			r.note(domain.ReasonUnparseable) // null 在 score 的 criteria 中本就不合法
		}
	}
	return r.reason, len(items)
}
