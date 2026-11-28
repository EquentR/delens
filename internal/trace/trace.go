// Package trace 提供请求 trace id 的生成、校验与上下文传递。
//
// 它是叶子包，可被任意内部包引用。
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
)

// HeaderName 是传递 trace id 的 HTTP 请求/响应头。
const HeaderName = "X-Request-Id"

const maxLen = 64

type ctxKey struct{}

// Valid 判断 trace id 是否合法：1–64 个字符，仅含字母、数字、点、下划线和连字符。
func Valid(id string) bool {
	if len(id) == 0 || len(id) > maxLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// New 生成一个随机 trace id（32 位十六进制）。
func New() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 失败属于不可恢复的系统错误。
		panic("trace: 无法读取随机数: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// WithContext 把 trace id 写入上下文。
func WithContext(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext 读取上下文中的 trace id；不存在时返回空字符串。
func FromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}
