package auth

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestValidateUsername(t *testing.T) {
	tests := []struct {
		name  string
		input string
		ok    bool
	}{
		{"普通用户名", "admin", true},
		{"含数字点下划线连字符", "a.b_c-9", true},
		{"最短 3 字符", "abc", true},
		{"最长 64 字符", strings.Repeat("x", 64), true},
		{"少于 3 字符", "ab", false},
		{"超过 64 字符", strings.Repeat("x", 65), false},
		{"空字符串", "", false},
		{"含空格", "a bc", false},
		{"含中文字符", "管理员", false},
		{"含特殊符号", "a@b", false},
		{"含斜杠", "a/b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateUsername(tt.input)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestValidatePassword(t *testing.T) {
	tests := []struct {
		name  string
		input string
		ok    bool
	}{
		{"12 字符下限", strings.Repeat("a", 12), true},
		{"足够长的普通密码", "correct-horse-battery-staple", true},
		{"恰好 72 字节", strings.Repeat("a", 72), true},
		{"少于 12 字符", strings.Repeat("a", 11), false},
		{"空密码", "", false},
		{"超过 72 字节（bcrypt 上限）", strings.Repeat("a", 73), false},
		{"多字节字符按字节计数", strings.Repeat("汉", 24), true},     // 72 字节
		{"多字节字符超过 72 字节", strings.Repeat("汉", 25), false}, // 75 字节
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePassword(tt.input)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
				assert.True(t, utf8.ValidString(err.Error()))
			}
		})
	}
}

func TestHashPassword_与CheckPassword往返(t *testing.T) {
	hash, err := HashPassword("correct-horse-9")
	require.NoError(t, err)
	assert.NotEmpty(t, hash)
	assert.NotContains(t, hash, "correct-horse-9", "哈希不得包含明文")
	// 是合法的 bcrypt 哈希。
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte("correct-horse-9")))
	assert.NoError(t, CheckPassword(hash, "correct-horse-9"))
	assert.Error(t, CheckPassword(hash, "wrong-password-9"), "错误密码不得通过")
	assert.Error(t, CheckPassword("not-a-bcrypt-hash", "correct-horse-9"), "非法哈希返回错误而非崩溃")
}

func TestDeriveUsername(t *testing.T) {
	tests := []struct {
		name      string
		email     string
		preferred string
		sub       string
		want      string
	}{
		{"邮箱本地部分", "alice@example.com", "", "sub-1", "alice"},
		{"邮箱含非法字符时清洗", "ali ce+tag@example.com", "", "sub-1", "alicetag"},
		{"优先使用 preferred_username（无邮箱时）", "", "bob.smith", "sub-1", "bob.smith"},
		{"邮箱优先于 preferred_username", "alice@example.com", "bob", "sub-1", "alice"},
		{"两者皆空时退回 sub", "", "", "sub-xyz_9", "sub-xyz_9"},
		{"非法字符全部剔除后退回 sub", "", "管理员", "sub-1", "sub-1"},
		{"超长时截断到 64 字符", strings.Repeat("a", 100) + "@example.com", "", "sub-1", strings.Repeat("a", 64)},
		{"大写转小写", "Alice.Smith@example.com", "", "sub-1", "alice.smith"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DeriveUsername(tt.email, tt.preferred, tt.sub)
			assert.Equal(t, tt.want, got)
			assert.NoError(t, ValidateUsername(got), "派生结果必须是合法用户名：%q", got)
		})
	}
}
