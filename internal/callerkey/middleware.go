package callerkey

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// Lookup 按密钥哈希校验密钥是否可用（存在且处于 active 状态）。
// 由仓储层实现，便于中间件用内存替身测试。
type Lookup interface {
	Authenticate(ctx context.Context, keyHash []byte) (bool, error)
}

// 鉴权失败响应的错误形状对齐 OpenAI 兼容 API 的公开约定
// （{"error": {"message", "type", "code"}}，HTTP 401；doc-derived，真实上游
// 错误体未经抓包核实，见信息缺口 I-01/I-08）。响应不区分"密钥不存在"与
// "密钥已禁用"，避免暴露密钥状态。
const (
	errTypeAuth = "invalid_request_error"
	errCodeKey  = "invalid_api_key"
)

func writeAuthError(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	msg, _ := json.Marshal(message)
	// 形状固定，不含用户输入的密钥内容。
	_, _ = w.Write([]byte(`{"error":{"message":` + string(msg) + `,"type":"` + errTypeAuth + `","code":"` + errCodeKey + `"}}`))
}

// extractBearer 从 Authorization 头取出 Bearer 值。缺失或不是 Bearer 时返回空。
func extractBearer(header string) string {
	const scheme = "Bearer "
	if len(header) <= len(scheme) || !strings.EqualFold(header[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(header[len(scheme):])
}

// Middleware 返回保护决策 API 入口（/v1/*）的鉴权中间件。
//
// 行为：缺失或非 Bearer 的 Authorization、形状非法的密钥、不存在或已禁用的密钥
// 一律在读取请求体之前以 401 拒绝；哈希查询出错时以同样的 401 拒绝（不暴露内部错误，
// 错误细节由 onError 回调记录）。密钥有效时调用 next。
func Middleware(lookup Lookup, onError func(error), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := extractBearer(r.Header.Get("Authorization"))
		if key == "" {
			writeAuthError(w, "缺少 API 密钥：请在 Authorization 头中携带 Bearer 密钥")
			return
		}
		hash, err := Parse(key)
		if err != nil {
			writeAuthError(w, "API 密钥无效")
			return
		}
		ok, err := lookup.Authenticate(r.Context(), hash)
		if err != nil {
			if onError != nil {
				onError(err)
			}
			writeAuthError(w, "API 密钥无效")
			return
		}
		if !ok {
			writeAuthError(w, "API 密钥无效")
			return
		}
		next.ServeHTTP(w, r)
	})
}
