package auth_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/auth"
)

func testKey(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}

func TestCrypto_加解密往返(t *testing.T) {
	c, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)

	ct, err := c.Encrypt("singleton", 1, []byte("SENTINEL-SECRET-1"))
	require.NoError(t, err)
	assert.NotContains(t, string(ct), "SENTINEL-SECRET-1", "密文不得包含明文")

	pt, err := c.Decrypt("singleton", 1, ct)
	require.NoError(t, err)
	assert.Equal(t, "SENTINEL-SECRET-1", string(pt))
}

func TestCrypto_相同明文每次密文不同(t *testing.T) {
	c, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)

	a, err := c.Encrypt("singleton", 1, []byte("x"))
	require.NoError(t, err)
	b, err := c.Encrypt("singleton", 1, []byte("x"))
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "随机 nonce 必须使密文不同")
}

func TestCrypto_AAD不一致时解密失败(t *testing.T) {
	c, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)
	ct, err := c.Encrypt("singleton", 1, []byte("x"))
	require.NoError(t, err)

	tests := []struct {
		name       string
		rowID      string
		keyVersion int
	}{
		{"行 ID 不同", "other-row", 1},
		{"key_version 不同", "singleton", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.Decrypt(tt.rowID, tt.keyVersion, ct)
			assert.ErrorIs(t, err, auth.ErrDecrypt)
		})
	}
}

func TestCrypto_密文被篡改时解密失败(t *testing.T) {
	c, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)
	ct, err := c.Encrypt("singleton", 1, []byte("x"))
	require.NoError(t, err)

	ct[len(ct)-1] ^= 0xff
	_, err = c.Decrypt("singleton", 1, ct)
	assert.ErrorIs(t, err, auth.ErrDecrypt)

	_, err = c.Decrypt("singleton", 1, []byte("太短"))
	assert.ErrorIs(t, err, auth.ErrDecrypt, "短于 nonce 的输入也必须是解密错误而不是 panic")
}

func TestCrypto_错误密钥解密失败且错误不含明文(t *testing.T) {
	c1, err := auth.NewCrypto(testKey(1))
	require.NoError(t, err)
	c2, err := auth.NewCrypto(testKey(2))
	require.NoError(t, err)

	ct, err := c1.Encrypt("singleton", 1, []byte("SENTINEL-SECRET-2"))
	require.NoError(t, err)
	_, err = c2.Decrypt("singleton", 1, ct)
	require.ErrorIs(t, err, auth.ErrDecrypt)
	assert.NotContains(t, err.Error(), "SENTINEL-SECRET-2")
	assert.Contains(t, err.Error(), "需同时恢复数据库与应用密钥")
}

func TestNewCrypto_密钥长度必须为32字节(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33, 64} {
		_, err := auth.NewCrypto(make([]byte, n))
		assert.Error(t, err, "长度 %d", n)
	}
}

func TestParseAppKey(t *testing.T) {
	valid := base64.StdEncoding.EncodeToString(testKey(7))
	tests := []struct {
		name    string
		in      string
		wantErr string
	}{
		{"有效", valid, ""},
		{"首尾空白被忽略", "  " + valid + "\n", ""},
		{"缺失", "", "DELENS_APP_KEY"},
		{"仅空白", "   ", "DELENS_APP_KEY"},
		{"不是 base64", "!!!不是base64!!!", "base64"},
		{"长度不足", base64.StdEncoding.EncodeToString(make([]byte, 16)), "32 字节"},
		{"长度过长", base64.StdEncoding.EncodeToString(make([]byte, 48)), "32 字节"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, err := auth.ParseAppKey(tt.in)
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, testKey(7), key)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			// 错误信息不得回显密钥原文。
			if strings.TrimSpace(tt.in) != "" {
				assert.NotContains(t, err.Error(), strings.TrimSpace(tt.in))
			}
		})
	}
}

func TestSettingsFromEnv(t *testing.T) {
	valid := base64.StdEncoding.EncodeToString(testKey(7))

	s, err := auth.SettingsFromEnv(map[string]string{"DELENS_APP_KEY": valid})
	require.NoError(t, err)
	assert.Equal(t, testKey(7), s.AppKey)
	assert.False(t, s.AllowInsecureLoopback, "默认不放宽 HTTPS")
	assert.False(t, s.AllowInsecureCookie, "默认不放宽 Cookie Secure")

	s, err = auth.SettingsFromEnv(map[string]string{
		"DELENS_APP_KEY":               valid,
		"DELENS_DEV_ALLOW_HTTP_ISSUER": "true",
		"DELENS_DEV_INSECURE_COOKIE":   "true",
	})
	require.NoError(t, err)
	assert.True(t, s.AllowInsecureLoopback)
	assert.True(t, s.AllowInsecureCookie)

	_, err = auth.SettingsFromEnv(map[string]string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_APP_KEY")

	_, err = auth.SettingsFromEnv(map[string]string{"DELENS_APP_KEY": valid, "DELENS_DEV_ALLOW_HTTP_ISSUER": "maybe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DEV_ALLOW_HTTP_ISSUER")

	_, err = auth.SettingsFromEnv(map[string]string{"DELENS_APP_KEY": valid, "DELENS_DEV_INSECURE_COOKIE": "maybe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DEV_INSECURE_COOKIE")
}
