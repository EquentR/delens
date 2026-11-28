package router_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/router"
)

func TestAggregatePolicy_降级策略矩阵(t *testing.T) {
	policies := router.PolicyMap{
		"a_open":   router.PolicyOpen,
		"b_open":   router.PolicyOpen,
		"c_close":  router.PolicyClose,
		"d_close":  router.PolicyClose,
		"x_broken": router.Policy("???"), // 非法策略视为未知
	}
	tests := []struct {
		name  string
		codes []string
		def   router.Policy
		want  router.Policy
	}{
		{"无关联分类取全局默认 open", nil, router.PolicyOpen, router.PolicyOpen},
		{"无关联分类取全局默认 close", nil, router.PolicyClose, router.PolicyClose},
		{"空切片同样取全局默认", []string{}, router.PolicyClose, router.PolicyClose},
		{"单个 open 分类，全局默认 close 时仍是 open（分类策略优先）", []string{"a_open"}, router.PolicyClose, router.PolicyOpen},
		{"单个 close 分类，全局默认 open 时是 close", []string{"c_close"}, router.PolicyOpen, router.PolicyClose},
		{"全部 open→open", []string{"a_open", "b_open"}, router.PolicyClose, router.PolicyOpen},
		{"任一 close→close", []string{"a_open", "c_close", "b_open"}, router.PolicyOpen, router.PolicyClose},
		{"多个 close→close", []string{"c_close", "d_close"}, router.PolicyOpen, router.PolicyClose},
		{"重复 code 不影响结果", []string{"a_open", "a_open"}, router.PolicyClose, router.PolicyOpen},
		{"未知分类被忽略：全部未知时取全局默认", []string{"ghost", "x_broken"}, router.PolicyClose, router.PolicyClose},
		{"未知分类被忽略：与已知 open 并存时是 open", []string{"ghost", "a_open"}, router.PolicyClose, router.PolicyOpen},
		{"未知分类被忽略：与已知 close 并存时是 close", []string{"ghost", "c_close"}, router.PolicyOpen, router.PolicyClose},
		{"全局默认非法时按 open 处理", nil, router.Policy(""), router.PolicyOpen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, router.AggregatePolicy(policies, tt.codes, tt.def))
		})
	}
}

func TestAggregatePolicy_没有策略来源时取全局默认(t *testing.T) {
	assert.Equal(t, router.PolicyClose, router.AggregatePolicy(nil, []string{"a"}, router.PolicyClose))
	assert.Equal(t, router.PolicyOpen, router.AggregatePolicy(nil, []string{"a"}, router.PolicyOpen))
}

func TestPolicy_Valid(t *testing.T) {
	assert.True(t, router.PolicyOpen.Valid())
	assert.True(t, router.PolicyClose.Valid())
	assert.False(t, router.Policy("").Valid())
	assert.False(t, router.Policy("OPEN").Valid())
}
