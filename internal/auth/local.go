package auth

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// 本地用户名与密码的校验规则（ADR-0003 附录 D.2/D.3）。
const (
	usernameMinLen = 3
	usernameMaxLen = 64
	passwordMinLen = 12
	// passwordMaxBytes 是 bcrypt 的输入上限：更长的密码会被静默截断，
	// 因此直接拒绝而不是截断，避免用户误以为完整密码生效。
	passwordMaxBytes = 72
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// ValidateUsername 校验本地登录名：3–64 字符，仅限 [a-zA-Z0-9_.-]。
// 与派生用户名共用同一规则，确保派生结果可以落库（users.username 的唯一约束不区分大小写由校验层统一为小写规避）。
func ValidateUsername(username string) error {
	if len(username) < usernameMinLen || len(username) > usernameMaxLen || !usernamePattern.MatchString(username) {
		return invalid("用户名须为 %d–%d 个字符，仅限字母、数字、点、下划线和连字符", usernameMinLen, usernameMaxLen)
	}
	return nil
}

// ValidatePassword 校验本地密码：至少 12 字符，且不超过 bcrypt 的 72 字节输入上限。
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < passwordMinLen {
		return invalid("密码长度须至少 %d 个字符", passwordMinLen)
	}
	if len(password) > passwordMaxBytes {
		return invalid("密码长度不能超过 %d 字节", passwordMaxBytes)
	}
	return nil
}

// HashPassword 用 bcrypt（默认成本）加密密码明文。调用前必须先通过 ValidatePassword。
func HashPassword(password string) (string, error) {
	sum, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(sum), nil
}

// CheckPassword 对比明文与库中的 bcrypt 哈希。哈希非法或密码不匹配都返回错误，
// 调用方应统一视为"凭证错误"，不区分原因（避免枚举）。
func CheckPassword(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

var invalidUsernameChars = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// DeriveUsername 为 OIDC 自动创建的用户派生本地登录名（ADR-0003 附录 D.3）：
// 优先取 email 的本地部分，其次 preferred_username，最后退回 sub；
// 剔除非法字符并统一为小写，超长时截断到上限。
// 唯一性冲突由调用方追加短后缀处理，本函数只保证结果符合格式约束。
func DeriveUsername(email, preferred, sub string) string {
	base := ""
	if at := strings.Index(email, "@"); at > 0 {
		base = email[:at]
	} else if preferred != "" {
		base = preferred
	} else {
		base = sub
	}
	base = strings.ToLower(invalidUsernameChars.ReplaceAllString(base, ""))
	if len(base) > usernameMaxLen {
		base = base[:usernameMaxLen]
	}
	// 清洗后为空或太短（例如非 ASCII 用户名被完全剔除）时退回 sub 清洗结果，再不行用固定前缀。
	if len(base) < usernameMinLen {
		base = strings.ToLower(invalidUsernameChars.ReplaceAllString(sub, ""))
		if len(base) > usernameMaxLen {
			base = base[:usernameMaxLen]
		}
	}
	if len(base) < usernameMinLen {
		base = "user"
	}
	return base
}
