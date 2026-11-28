package router

// Policy 是降级策略（ADR-0007 第 4 条）。取值与 risk.DegradePolicy 的字符串一致，
// 但本包不 import risk：由装配层把分类索引适配为 CategoryPolicies。
type Policy string

const (
	// PolicyOpen 是 Fail-Open：上游失败时返回协议安全响应（条件不满足时返回协议风格的 5xx）。
	PolicyOpen Policy = "open"
	// PolicyClose 是 Fail-Close：上游失败时返回协议风格的 5xx 错误。
	PolicyClose Policy = "close"
)

// Valid 报告策略是否是已知取值。
func (p Policy) Valid() bool { return p == PolicyOpen || p == PolicyClose }

// CategoryPolicies 由消费方（路由）定义，向路由提供各分类的降级策略。
// 装配层（TASK-18）用当前快照的分类索引实现它；快照在一次请求内不变，因此同一请求内的
// 所有查询结果一致，热更新不会让一次降级判定读到半新半旧的策略。
type CategoryPolicies interface {
	// DegradePolicy 返回分类 code 的降级策略；分类不存在（如已被删除）时 ok 为 false。
	DegradePolicy(code string) (p Policy, ok bool)
}

// PolicyMap 是以 map 实现的 CategoryPolicies，供测试与简单装配使用。
type PolicyMap map[string]Policy

// DegradePolicy 实现 CategoryPolicies。取值非法的条目视为不存在。
func (m PolicyMap) DegradePolicy(code string) (Policy, bool) {
	p, ok := m[code]
	if !ok || !p.Valid() {
		return "", false
	}
	return p, true
}

// AggregatePolicy 聚合降级策略（OD-06）：codes 是本次请求注入的分类与命中规则关联分类的并集。
//
//   - 任一已知分类的策略为 close → close；
//   - 否则只要有已知分类（全部为 open）→ open；
//   - 没有任何已知分类（无关联分类，或分类均已不存在）→ 全局默认 def（def 非法时按 open）。
func AggregatePolicy(policies CategoryPolicies, codes []string, def Policy) Policy {
	known := false
	if policies != nil {
		for _, code := range codes {
			p, ok := policies.DegradePolicy(code)
			if !ok {
				continue
			}
			if p == PolicyClose {
				return PolicyClose
			}
			known = true
		}
	}
	if known {
		return PolicyOpen
	}
	if def == PolicyClose {
		return PolicyClose
	}
	return PolicyOpen
}
