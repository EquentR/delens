package auth_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
)

func TestGenerateInitToken_长度熵与哈希(t *testing.T) {
	tok1, hash1, err := auth.GenerateInitToken()
	require.NoError(t, err)
	tok2, hash2, err := auth.GenerateInitToken()
	require.NoError(t, err)

	assert.NotEqual(t, tok1, tok2)
	assert.NotEqual(t, hash1, hash2)
	// 256 位随机数的 base64url（无填充）是 43 个字符。
	assert.Len(t, tok1, 43)
	assert.Len(t, hash1, 32, "SHA-256 哈希")
	assert.NotContains(t, string(hash1), tok1, "哈希中不得含明文令牌")
}

func TestMatchInitToken(t *testing.T) {
	tok, hash, err := auth.GenerateInitToken()
	require.NoError(t, err)

	assert.True(t, auth.MatchInitToken(tok, hash))
	assert.False(t, auth.MatchInitToken(tok+"x", hash))
	assert.False(t, auth.MatchInitToken("", hash))
	assert.False(t, auth.MatchInitToken(tok, nil), "库中无哈希（令牌已作废）时任何令牌都不匹配")
	assert.False(t, auth.MatchInitToken("", nil), "空令牌不得匹配空哈希")
}

func TestAttemptLimiter_窗口内失败达到上限后拒绝并在窗口结束后恢复(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	l := auth.NewAttemptLimiter(3, time.Minute, func() time.Time { return now })

	for i := 0; i < 3; i++ {
		require.True(t, l.Allow(), "第 %d 次失败前应放行", i+1)
		l.Fail()
	}
	assert.False(t, l.Allow(), "达到上限后拒绝")

	now = now.Add(59 * time.Second)
	assert.False(t, l.Allow(), "窗口未结束仍然拒绝")

	now = now.Add(2 * time.Second)
	assert.True(t, l.Allow(), "窗口结束后恢复")
}

func TestAttemptLimiter_Reset清除失败计数(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	l := auth.NewAttemptLimiter(2, time.Minute, func() time.Time { return now })
	l.Fail()
	l.Fail()
	require.False(t, l.Allow())
	l.Reset()
	assert.True(t, l.Allow())
}
