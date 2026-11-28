package callerkey_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/callerkey"
)

func TestGenerate生成合法密钥(t *testing.T) {
	key, err := callerkey.Generate()
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(key, callerkey.Prefix))
	assert.True(t, callerkey.Validate(key), "生成的密钥必须通过形状校验")
	// dlns- 前缀 + 43 个 base64url 字符
	assert.Len(t, key, len(callerkey.Prefix)+43)
}

func TestGenerate每次生成不同密钥(t *testing.T) {
	a, err := callerkey.Generate()
	require.NoError(t, err)
	b, err := callerkey.Generate()
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
}

func TestValidate拒绝非法形状(t *testing.T) {
	valid, err := callerkey.Generate()
	require.NoError(t, err)
	body := strings.TrimPrefix(valid, callerkey.Prefix)

	cases := map[string]string{
		"空字符串":  "",
		"无前缀":   body,
		"错误前缀":  "sk-" + body,
		"过短":    callerkey.Prefix + body[:len(body)-1],
		"过长":    callerkey.Prefix + body + "A",
		"非法字符":  callerkey.Prefix + strings.Repeat("!", 43),
		"含空白":   " " + valid,
		"前缀大小写": "DLNS-" + body,
	}
	for name, key := range cases {
		assert.False(t, callerkey.Validate(key), name)
	}
}

func TestHash稳定且不含明文特征(t *testing.T) {
	key, err := callerkey.Generate()
	require.NoError(t, err)
	h1 := callerkey.Hash(key)
	h2 := callerkey.Hash(key)
	require.Len(t, h1, 32)
	assert.Equal(t, h1, h2)
	other, err := callerkey.Generate()
	require.NoError(t, err)
	assert.NotEqual(t, h1, callerkey.Hash(other))
}

func TestParse非法密钥返回ErrMalformed(t *testing.T) {
	_, err := callerkey.Parse("not-a-key")
	assert.ErrorIs(t, err, callerkey.ErrMalformed)

	key, genErr := callerkey.Generate()
	require.NoError(t, genErr)
	h, err := callerkey.Parse(key)
	require.NoError(t, err)
	assert.Equal(t, callerkey.Hash(key), h)
}
