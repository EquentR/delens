package auth

import (
	"fmt"
	"strconv"
	"strings"
)

// DevAllowHTTPIssuerEnv 是本机开发开关：设为 true 时，issuer、discovery 端点与 redirect URI
// 允许使用回环地址的 HTTP。默认关闭。
const DevAllowHTTPIssuerEnv = "DELENS_DEV_ALLOW_HTTP_ISSUER"

// DevInsecureCookieEnv 是开发/内网 HTTP 调试开关：设为 true 时，会话与登录绑定 Cookie
// 不再要求 Secure（允许通过非 localhost 的纯 HTTP 局域网地址保存和回传 Cookie）。
// 默认关闭，生产环境严禁开启。
const DevInsecureCookieEnv = "DELENS_DEV_INSECURE_COOKIE"

// Settings 是 internal/auth 从环境读取的设置。它们不属于 config.Config：
// 应用密钥是机密，且配置结构不得含 OIDC 相关字段。
type Settings struct {
	// AppKey 是 32 字节应用密钥（DELENS_APP_KEY）。
	AppKey []byte
	// AllowInsecureLoopback 对应 DELENS_DEV_ALLOW_HTTP_ISSUER。
	AllowInsecureLoopback bool
	// AllowInsecureCookie 对应 DELENS_DEV_INSECURE_COOKIE。
	AllowInsecureCookie bool
}

// SettingsFromEnv 解析环境变量。应用密钥缺失或格式错误时返回错误（调用方应使启动失败）。
// 错误信息不回显密钥取值。
func SettingsFromEnv(env map[string]string) (Settings, error) {
	return ParseSettings(env[AppKeyEnv], env[DevAllowHTTPIssuerEnv], env[DevInsecureCookieEnv])
}

// ParseSettings 从显式取值构造 Settings：appKey 为 base64 编码的 32 字节密钥串，
// devAllowHTTP 与 devInsecureCookie 为 "true"/"false" 文本（空表示 false）。装配层在合并配置机密后调用，
// 使密钥来源（YAML/环境变量）的解析在 main 中显式可见，而非隐藏于环境读取（阶段 3）。
func ParseSettings(appKey, devAllowHTTP string, devInsecureCookie ...string) (Settings, error) {
	key, err := ParseAppKey(appKey)
	if err != nil {
		return Settings{}, err
	}
	allowHTTP, err := parseBoolSetting(DevAllowHTTPIssuerEnv, devAllowHTTP)
	if err != nil {
		return Settings{}, err
	}
	var rawInsecureCookie string
	if len(devInsecureCookie) > 0 {
		rawInsecureCookie = devInsecureCookie[0]
	}
	allowInsecureCookie, err := parseBoolSetting(DevInsecureCookieEnv, rawInsecureCookie)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		AppKey:                key,
		AllowInsecureLoopback: allowHTTP,
		AllowInsecureCookie:   allowInsecureCookie,
	}, nil
}

func parseBoolSetting(envName, raw string) (bool, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s 必须是 true 或 false", envName)
	}
	return b, nil
}
