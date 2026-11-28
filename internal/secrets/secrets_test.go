package secrets_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/secrets"
)

func testCipher(t *testing.T) *secrets.Cipher {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	c, err := secrets.New(key)
	require.NoError(t, err)
	return c
}

func TestEncryptDecrypt往返(t *testing.T) {
	c := testCipher(t)
	ct, err := c.Encrypt("delens/upstream/systemone/v1", []byte("secret-token"))
	require.NoError(t, err)
	pt, err := c.Decrypt("delens/upstream/systemone/v1", ct)
	require.NoError(t, err)
	assert.Equal(t, "secret-token", string(pt))
}

func TestDecrypt错误AAD失败(t *testing.T) {
	c := testCipher(t)
	ct, err := c.Encrypt("delens/upstream/systemone/v1", []byte("x"))
	require.NoError(t, err)
	_, err = c.Decrypt("delens/upstream/decisions/v1", ct)
	assert.ErrorIs(t, err, secrets.ErrDecrypt)
}

func TestNew密钥长度校验(t *testing.T) {
	_, err := secrets.New([]byte("short"))
	assert.Error(t, err)
}

func TestDecrypt篡改密文失败(t *testing.T) {
	c := testCipher(t)
	ct, err := c.Encrypt("aad", []byte("payload"))
	require.NoError(t, err)
	ct[len(ct)-1] ^= 0xff
	_, err = c.Decrypt("aad", ct)
	assert.ErrorIs(t, err, secrets.ErrDecrypt)
}
