// Package callerkey 实现调用方 API Key 的生成、哈希与鉴权。
//
// 调用方 API Key 是调用方访问决策 API 入口（/v1/*）的凭证，格式为
// "dlns-" + 32 字节随机数的 base64url（无填充）编码。库中只存 SHA-256 哈希，
// 明文仅在签发时一次性返回（ADR-0009）。它与上游凭证、管理会话是不同用途的凭据。
package callerkey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// Prefix 是所有调用方 API Key 的固定前缀，便于在日志与脱敏规则中识别。
const Prefix = "dlns-"

// keyBytes 是密钥的随机部分字节数（base64url 编码后 43 字符）。
const keyBytes = 32

// 校验错误。错误文本不含密钥内容。
var (
	// ErrMalformed 表示密钥形状不合法（无前缀、长度不符或含非法字符）。
	ErrMalformed = errors.New("密钥格式不正确")
)

// Generate 生成一个新的调用方 API Key 明文。
func Generate() (string, error) {
	buf := make([]byte, keyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// Validate 检查密钥形状是否合法（前缀 + 43 个 base64url 字符）。
func Validate(key string) bool {
	if !strings.HasPrefix(key, Prefix) {
		return false
	}
	body := strings.TrimPrefix(key, Prefix)
	if len(body) != base64.RawURLEncoding.EncodedLen(keyBytes) {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(body)
	return err == nil
}

// Hash 返回密钥的 SHA-256 哈希。哈希是库中唯一存储形式。
func Hash(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// Parse 校验密钥形状并返回其哈希；形状不合法时返回 ErrMalformed。
func Parse(key string) ([]byte, error) {
	if !Validate(key) {
		return nil, ErrMalformed
	}
	return Hash(key), nil
}
