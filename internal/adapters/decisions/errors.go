package decisions

import "github.com/EquentR/delens/internal/adapter"

// 本地错误体：采用 OpenAI 风格常见的 {"error": {message, type, param, code}} 形状。
// 官方文档只引用了 error.type、error.code、error.param 字段名，没有 Decisions 端点的完整示例体，
// 因此错误体 fixture 保持 pending（I-01），不承诺字节级兼容。
// 为避免泄漏，错误体不回显 detail（detail 面向运维，只进日志）。
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

// ErrorResponse 生成协议风格的本地错误响应，对同一输入输出稳定。
func (a *Adapter) ErrorResponse(kind adapter.ErrorKind, _ string) adapter.ErrorResponse {
	status, typ, msg := 400, "invalid_request_error", "请求无效"
	switch kind {
	case adapter.ErrBodyTooLarge:
		status, msg = 413, "请求体超过大小上限"
	case adapter.ErrInvalidJSON:
		msg = "请求体不是合法 JSON"
	case adapter.ErrInvalidTraceID:
		msg = "trace id 非法"
	case adapter.ErrMethodNotAllowed:
		status, msg = 405, "不支持该 HTTP 方法"
	case adapter.ErrUnsupportedMediaType:
		status, msg = 415, "仅支持 application/json"
	case adapter.ErrNotReady:
		status, typ, msg = 503, "server_error", "服务尚未就绪"
	case adapter.ErrUpstreamFailure:
		status, typ, msg = 502, "server_error", "决策上游失败"
	case adapter.ErrInternal:
		status, typ, msg = 500, "server_error", "内部错误"
	}
	return adapter.ErrorResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        marshal(errorBody{Error: errorDetail{Message: msg, Type: typ, Code: string(kind)}}),
	}
}
