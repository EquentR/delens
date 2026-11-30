package decisions

import (
	"encoding/json"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// Parse 解析请求。
//
// 本地拒绝只限无法转发的情形：trace id 非法、体积超限、请求体不是合法 JSON。其余一切
// （结构无效、不支持的特性、未知问题类型、重复键）都标记透传并给出原因码，原样转发由上游
// 返回原生错误（ADR-0007 第 6 条）；此时仍尽力填充 Model、Payload、Questions 供审计使用。
func (a *Adapter) Parse(body []byte, traceID string) (*domain.ParsedRequest, error) {
	if !trace.Valid(traceID) {
		return nil, &adapter.RejectError{Kind: adapter.ErrInvalidTraceID, Detail: "trace id 非法"}
	}
	if len(body) > MaxBodyBytes {
		return nil, &adapter.RejectError{Kind: adapter.ErrBodyTooLarge, Detail: "请求体超过上限"}
	}
	if !json.Valid(body) {
		return nil, &adapter.RejectError{Kind: adapter.ErrInvalidJSON, Detail: "请求体不是合法 JSON"}
	}

	req := &domain.ParsedRequest{TraceID: traceID, Protocol: Protocol, Raw: body}
	var s issues

	tree, dup, err := decodeTree(body)
	if err != nil { // json.Valid 已通过，理论上不会发生
		return finish(req, issues{worst: domain.ReasonUnparseable}), nil
	}
	if dup {
		s.add(domain.ReasonUnparseable)
	}
	root, ok := tree.(map[string]any)
	if !ok {
		s.add(domain.ReasonUnparseable)
		return finish(req, s), nil
	}

	for k, v := range root {
		switch k {
		case "model", "input", "questions":
		default:
			check, known := optionalTopLevel[k]
			if !known {
				s.add(domain.ReasonUnsupportedFeature)
			} else if !check(v) {
				s.add(domain.ReasonUnparseable)
			}
		}
	}

	if model, ok := root["model"].(string); ok {
		req.Model = model
	} else {
		s.add(domain.ReasonUnparseable)
	}

	if input, present := root["input"]; present {
		switch input.(type) {
		case string:
			req.Payload = input
		case []any:
			req.Payload = scanInput(input, &s)
		default:
			s.add(domain.ReasonUnparseable)
		}
	} else {
		s.add(domain.ReasonUnparseable)
	}

	qs, ok := root["questions"].([]any)
	if !ok || len(qs) < 1 || len(qs) > MaxQuestions {
		s.add(domain.ReasonUnparseable)
		return finish(req, s), nil
	}
	for i, node := range qs {
		def := analyzeQuestion(node, &s)
		req.Questions = append(req.Questions, domain.Question{
			ID: def.Name, Index: i, SourceType: def.Type, Kind: kindOf(def.Type),
			OptionCount: len(def.Choices), LevelCount: len(def.Levels),
		})
	}
	return finish(req, s), nil
}

// finish 根据收集到的原因决定是否透传。
func finish(req *domain.ParsedRequest, s issues) *domain.ParsedRequest {
	if s.worst != "" {
		req.Passthrough = true
		req.PassthroughReason = s.worst
	}
	return req
}
