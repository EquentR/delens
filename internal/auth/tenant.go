package auth

import (
	"errors"
	"fmt"
	"strings"
)

// emailDomainClaim 是特殊的约束名：比较 email 声明的域名部分，而非同名声明。
const emailDomainClaim = "email_domain"

type tenantRule struct {
	name   string
	values []string
}

// TenantConstraint 是解析后的租户/域约束（格式见 ADR-0003 附录 B.4）。零值与空约束等价：不限制。
type TenantConstraint struct {
	rules []tenantRule
}

// ParseTenantConstraint 解析逗号分隔的 `名称=值1|值2` 条件列表。空字符串表示不限制。
func ParseTenantConstraint(s string) (*TenantConstraint, error) {
	s = strings.TrimSpace(s)
	c := &TenantConstraint{}
	if s == "" {
		return c, nil
	}
	for _, part := range strings.Split(s, ",") {
		name, rawValues, ok := strings.Cut(strings.TrimSpace(part), "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" || strings.ContainsAny(name, " \t|") {
			return nil, errors.New(`租户/域约束格式应为 "名称=值1|值2"，多个条件以逗号分隔`)
		}
		var values []string
		for _, v := range strings.Split(rawValues, "|") {
			if v = strings.TrimSpace(v); v != "" {
				values = append(values, v)
			}
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("租户/域约束 %q 缺少取值", name)
		}
		c.rules = append(c.rules, tenantRule{name: name, values: values})
	}
	return c, nil
}

// Check 校验 ID Token 声明满足全部条件。错误消息只含约束名，不回显声明的取值。
func (c *TenantConstraint) Check(claims map[string]any) error {
	if c == nil {
		return nil
	}
	for _, r := range c.rules {
		if r.name == emailDomainClaim {
			if !emailDomainMatches(claims, r.values) {
				return errors.New("邮箱域不满足租户/域约束")
			}
			continue
		}
		got, _ := claims[r.name].(string)
		if got == "" || !containsExact(r.values, got) {
			return fmt.Errorf("声明 %s 不满足租户/域约束", r.name)
		}
	}
	return nil
}

func emailDomainMatches(claims map[string]any, domains []string) bool {
	if verified, ok := claims["email_verified"].(bool); ok && !verified {
		return false
	}
	email, _ := claims["email"].(string)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return false
	}
	domain := email[at+1:]
	for _, d := range domains {
		if strings.EqualFold(d, domain) {
			return true
		}
	}
	return false
}

func containsExact(values []string, got string) bool {
	for _, v := range values {
		if v == got {
			return true
		}
	}
	return false
}
