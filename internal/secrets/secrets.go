// Package secrets 提供应用级密钥的 AES-256-GCM 加解密原语。
//
// 与 internal/auth 的 OIDC 加密同源（DELENS_APP_KEY，32 字节），但 AAD 由调用方按用途
// 指定（例如 "delens/upstream/<protocol>/v<version>"），使不同用途的密文互相不可搬用。
// 新增用途时必须使用各自独立的 AAD 前缀，不得复用其他用途的前缀。
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// ErrDecrypt 表示无法解密：密钥错误、AAD 不一致或密文被篡改。错误文本不含明文与密文。
var ErrDecrypt = errors.New("无法解密已存储的凭证：需同时恢复数据库与应用密钥（DELENS_APP_KEY）")

const keyBytes = 32

// Cipher 使用 AES-256-GCM 按用途 AAD 加解密。
type Cipher struct {
	aead cipher.AEAD
}

// New 用 32 字节密钥创建 Cipher。
func New(key []byte) (*Cipher, error) {
	if len(key) != keyBytes {
		return nil, fmt.Errorf("应用密钥必须是 32 字节（实际 %d 字节）", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化加密器失败：%w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化加密器失败：%w", err)
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt 加密 plaintext，返回 nonce ‖ 密文。aad 为空时按无附加数据加密（不推荐）。
func (c *Cipher) Encrypt(aad string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成随机数失败：%w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, []byte(aad)), nil
}

// Decrypt 解密 Encrypt 的输出。任何失败都返回 ErrDecrypt。
func (c *Cipher) Decrypt(aad string, ciphertext []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	if len(ciphertext) < ns+c.aead.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := c.aead.Open(nil, ciphertext[:ns], ciphertext[ns:], []byte(aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}
