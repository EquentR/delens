package upstream

import (
	"context"
	"fmt"
)

// Kind 是上游失败的分类。路由（TASK-17）按它决定降级或原样回传。
type Kind string

const (
	// KindTimeout 是请求（含读取响应体）超过超时或调用方截止时间。可降级。
	KindTimeout Kind = "timeout"
	// KindNetwork 是连接、读写等网络层错误（含连接被拒绝）。可降级。
	KindNetwork Kind = "network"
	// KindStatus5xx 是上游 5xx。可降级。
	KindStatus5xx Kind = "status_5xx"
	// KindStatus429 是上游限流。可降级。
	KindStatus429 Kind = "status_429"
	// KindStatus4xx 是上游对调用方请求的 4xx（401/403/429 除外）。调用方错误：
	// 不降级，Do 同时返回 Response，响应应原样回传给调用方。
	KindStatus4xx Kind = "status_4xx"
	// KindAuth 是上游返回 401/403：DeLens 自身凭证有问题。按可降级处理并告警。
	KindAuth Kind = "auth"
	// KindOversize 是响应体超过上限。可降级。
	KindOversize Kind = "oversize"
	// KindNotJSON 是 2xx 响应的体不是合法 JSON。可降级。
	KindNotJSON Kind = "not_json"
	// KindUnexpectedStatus 是 1xx/3xx 等非预期状态码（重定向不跟随）。可降级。
	KindUnexpectedStatus Kind = "unexpected_status"
	// KindNotConfigured 表示该协议没有配置上游端点。可降级（无上游可调用）。
	KindNotConfigured Kind = "not_configured"
	// KindCircuitOpen 表示该协议池内全部活跃账号均处于被动熔断冷却期。可降级。
	KindCircuitOpen Kind = "circuit_open"
	// KindCanceled 表示调用方取消了请求。不可降级：调用方已不再等待。
	KindCanceled Kind = "canceled"
)

// Error 是类型化的上游错误。Error() 只含固定的中文说明与状态码，
// 不含上游地址、请求体、响应体与凭证。
type Error struct {
	Kind Kind
	// StatusCode 是上游状态码；没有收到响应时为 0。
	StatusCode int

	// cause 仅用于 errors.Is（context.DeadlineExceeded / context.Canceled），不参与 Error()。
	cause error
}

// Fallback 报告该失败是否应触发降级（ADR-0007 第 4 条）。
// KindStatus4xx 是调用方错误，原样回传；KindCanceled 表示调用方已离开，均不降级。
func (e *Error) Fallback() bool {
	switch e.Kind {
	case KindStatus4xx, KindCanceled:
		return false
	default:
		return true
	}
}

// Unwrap 对超时与取消返回对应的 context 错误，其余分类返回 nil。
func (e *Error) Unwrap() error { return e.cause }

func (e *Error) Error() string {
	var msg string
	switch e.Kind {
	case KindTimeout:
		msg = "上游请求超时"
	case KindNetwork:
		msg = "上游网络错误"
	case KindStatus5xx:
		msg = "上游返回服务端错误"
	case KindStatus429:
		msg = "上游限流"
	case KindStatus4xx:
		msg = "上游拒绝了请求（调用方错误）"
	case KindAuth:
		msg = "上游拒绝了 DeLens 的凭证"
	case KindOversize:
		msg = "上游响应体超过上限"
	case KindNotJSON:
		msg = "上游响应不是合法 JSON"
	case KindUnexpectedStatus:
		msg = "上游返回了非预期的状态码"
	case KindNotConfigured:
		msg = "该协议未配置上游端点"
	case KindCircuitOpen:
		msg = "该协议上游账号均已触发熔断保护"
	case KindCanceled:
		msg = "请求已被调用方取消"
	default:
		msg = "上游调用失败"
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s（状态码 %d）", msg, e.StatusCode)
	}
	return msg
}

func newError(kind Kind, status int) *Error {
	e := &Error{Kind: kind, StatusCode: status}
	switch kind {
	case KindTimeout:
		e.cause = context.DeadlineExceeded
	case KindCanceled:
		e.cause = context.Canceled
	}
	return e
}
