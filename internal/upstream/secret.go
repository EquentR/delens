package upstream

import "strings"

const redacted = "[REDACTED]"

// Secret 是上游凭证。它在任何格式化、日志与序列化路径上都输出脱敏占位，
// 只有 Reveal 能取回原值，且仅供本包设置 Authorization 头使用。
//
// 它与 internal/auth 对 DELENS_APP_KEY 的处理风格一致：密钥不进入 config.Config，
// 由使用方直接从环境读取。
type Secret struct{ v string }

// NewSecret 用取值创建凭证；取值首尾空白会被去除。
func NewSecret(v string) Secret { return Secret{v: strings.TrimSpace(v)} }

// IsEmpty 判断凭证是否为空。
func (s Secret) IsEmpty() bool { return s.v == "" }

// Reveal 返回凭证原值。调用方不得把它写入日志、错误或审计。
func (s Secret) Reveal() string { return s.v }

// String 返回脱敏占位（fmt 的 %v、%s、%q 均经由它）。
func (Secret) String() string { return redacted }

// GoString 使 %#v 同样脱敏。
func (Secret) GoString() string { return redacted }

// MarshalText 使 JSON 等文本序列化输出脱敏占位。
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
