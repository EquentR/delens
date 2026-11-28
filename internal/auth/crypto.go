// Package auth 实现 OIDC 配置的加密存储、一次性初始化流程与授权码流程的回调校验。
//
// 范围（TASK-19）：初始化令牌、应用密钥加密、状态机、discovery 校验、授权码流程与
// "已验证身份"的产出。用户、会话与管理员授权属于 TASK-20。
package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// AppKeyEnv 是承载应用密钥的环境变量名。
const AppKeyEnv = "DELENS_APP_KEY"

// CurrentKeyVersion 是当前使用的密钥版本。阶段一只支持版本 1，轮换的执行属于后续阶段。
const CurrentKeyVersion = 1

const appKeyBytes = 32

// ErrDecrypt 表示无法解密：密钥错误、AAD 不一致或密文被篡改。
// 错误文本只给出恢复指引，不含明文、密文或密钥。
var ErrDecrypt = errors.New("无法解密已存储的 OIDC 配置：需同时恢复数据库与应用密钥（DELENS_APP_KEY）")

// ParseAppKey 把 DELENS_APP_KEY 的取值解析为 32 字节密钥。错误信息不回显取值。
func ParseAppKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("缺少应用密钥 %s：需要 32 字节密钥的 base64 编码", AppKeyEnv)
	}
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%s 不是有效的 base64 编码", AppKeyEnv)
	}
	if len(key) != appKeyBytes {
		return nil, fmt.Errorf("%s 解码后必须是 32 字节（实际 %d 字节）", AppKeyEnv, len(key))
	}
	return key, nil
}

// Crypto 使用 AES-256-GCM 加解密 client secret。行 ID 与 key_version 作为附加认证数据，
// 使密文无法被搬到其他行或其他密钥版本下使用。
type Crypto struct {
	aead cipher.AEAD
}

// NewCrypto 用 32 字节密钥创建 Crypto。
func NewCrypto(key []byte) (*Crypto, error) {
	if len(key) != appKeyBytes {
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
	return &Crypto{aead: aead}, nil
}

func aad(rowID string, keyVersion int) []byte {
	return []byte("delens/oidc_config/" + rowID + "/v" + strconv.Itoa(keyVersion))
}

// Encrypt 加密 plaintext，返回 nonce ‖ 密文。
func (c *Crypto) Encrypt(rowID string, keyVersion int, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成随机数失败：%w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, aad(rowID, keyVersion)), nil
}

// Decrypt 解密 Encrypt 的输出。任何失败都返回 ErrDecrypt。
func (c *Crypto) Decrypt(rowID string, keyVersion int, ciphertext []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	if len(ciphertext) < ns+c.aead.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := c.aead.Open(nil, ciphertext[:ns], ciphertext[ns:], aad(rowID, keyVersion))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}
