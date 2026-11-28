package auth

import (
	"fmt"
	"strconv"
	"strings"
)

// DevAllowHTTPIssuerEnv 是本机开发开关：设为 true 时，issuer、discovery 端点与 redirect URI
// 允许使用回环地址的 HTTP。默认关闭。
const DevAllowHTTPIssuerEnv = "DELENS_DEV_ALLOW_HTTP_ISSUER"

// Settings 是 internal/auth 从环境读取的设置。它们不属于 config.Config：
// 应用密钥是机密，且配置结构不得含 OIDC 相关字段。
type Settings struct {
	// AppKey 是 32 字节应用密钥（DELENS_APP_KEY）。
	AppKey []byte
	// AllowInsecureLoopback 对应 DELENS_DEV_ALLOW_HTTP_ISSUER。
	AllowInsecureLoopback bool
}

// SettingsFromEnv 解析环境变量。应用密钥缺失或格式错误时返回错误（调用方应使启动失败）。
// 错误信息不回显密钥取值。
func SettingsFromEnv(env map[string]string) (Settings, error) {
	key, err := ParseAppKey(env[AppKeyEnv])
	if err != nil {
		return Settings{}, err
	}
	s := Settings{AppKey: key}
	if v := strings.TrimSpace(env[DevAllowHTTPIssuerEnv]); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Settings{}, fmt.Errorf("%s 必须是 true 或 false", DevAllowHTTPIssuerEnv)
		}
		s.AllowInsecureLoopback = b
	}
	return s, nil
}
