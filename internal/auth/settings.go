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
	return ParseSettings(env[AppKeyEnv], env[DevAllowHTTPIssuerEnv])
}

// ParseSettings 从显式取值构造 Settings：appKey 为 base64 编码的 32 字节密钥串，
// devAllowHTTP 为 "true"/"false" 文本（空表示 false）。装配层在合并配置机密后调用，
// 使密钥来源（YAML/环境变量）的解析在 main 中显式可见，而非隐藏于环境读取（阶段 3）。
func ParseSettings(appKey, devAllowHTTP string) (Settings, error) {
	key, err := ParseAppKey(appKey)
	if err != nil {
		return Settings{}, err
	}
	s := Settings{AppKey: key}
	if v := strings.TrimSpace(devAllowHTTP); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Settings{}, fmt.Errorf("%s 必须是 true 或 false", DevAllowHTTPIssuerEnv)
		}
		s.AllowInsecureLoopback = b
	}
	return s, nil
}
