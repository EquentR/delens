package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

const initTokenBytes = 32

// GenerateInitToken 生成 256 位随机初始化令牌，返回明文（base64url，无填充）与 SHA-256 哈希。
// 明文只能被打印一次，库中只保存哈希。
func GenerateInitToken() (plain string, hash []byte, err error) {
	b := make([]byte, initTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("生成初始化令牌失败：%w", err)
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, hashToken(plain), nil
}

func hashToken(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// MatchInitToken 以常量时间比较明文令牌与库中哈希。库中无哈希（令牌已作废）或令牌为空时一律不匹配。
func MatchInitToken(plain string, hash []byte) bool {
	if plain == "" || len(hash) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(hashToken(plain), hash) == 1
}

// AttemptLimiter 是全局固定窗口的失败限速器：窗口内失败次数达到上限后拒绝一切尝试，
// 直到窗口结束。不按来源区分，因为反向代理后来源 IP 不可信（ADR-0003 附录 B.1）。
type AttemptLimiter struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	now      func() time.Time
	start    time.Time
	failures int
}

// NewAttemptLimiter 创建限速器。now 为空时使用 time.Now。
func NewAttemptLimiter(max int, window time.Duration, now func() time.Time) *AttemptLimiter {
	if now == nil {
		now = time.Now
	}
	return &AttemptLimiter{max: max, window: window, now: now}
}

// expire 在窗口结束后清零计数，调用者须持锁。
func (l *AttemptLimiter) expire() {
	if l.failures > 0 && !l.now().Before(l.start.Add(l.window)) {
		l.failures = 0
	}
}

// Allow 报告当前是否允许尝试。
func (l *AttemptLimiter) Allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire()
	return l.failures < l.max
}

// Fail 记录一次失败。
func (l *AttemptLimiter) Fail() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire()
	if l.failures == 0 {
		l.start = l.now()
	}
	l.failures++
}

// Reset 清除失败计数。
func (l *AttemptLimiter) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = 0
}
