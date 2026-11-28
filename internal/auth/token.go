package auth

import (
	"crypto/sha256"
)

// hashToken 返回令牌的 SHA-256：会话令牌与登录流程绑定值在库中/内存中只存哈希。
func hashToken(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}
