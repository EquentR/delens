//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestRuleStore_Save后Load得到相同规则且版本递增(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)

	// 空库：版本 0，没有规则。
	v0, defs0, err := rs.Load(ctx(t))
	require.NoError(t, err)
	assert.EqualValues(t, 0, v0)
	assert.Empty(t, defs0)

	want := []rules.Definition{
		{ID: "allow-1", Kind: rules.KindAllow, Pattern: "安全词", Enabled: true},
		{ID: "kw-1", Kind: rules.KindKeyword, Pattern: "攻击", Enabled: true, CategoryCode: "violence", Priority: 5},
		{ID: "re-1", Kind: rules.KindRegex, Pattern: `\d{4}-\d{4}`, Enabled: false},
	}
	v1, err := rs.Save(ctx(t), want)
	require.NoError(t, err)
	assert.EqualValues(t, 1, v1)

	v, got, err := rs.Load(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, v1, v)
	assert.ElementsMatch(t, want, got)

	// 再次保存（整体替换）：删除不在集合中的规则，版本继续递增。
	v2, err := rs.Save(ctx(t), want[:1])
	require.NoError(t, err)
	assert.EqualValues(t, 2, v2)
	_, got, err = rs.Load(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, want[:1], got)
}

func TestRuleStore_Save拒绝非法规则且不写入任何数据(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)

	good := []rules.Definition{{ID: "kw-1", Kind: rules.KindKeyword, Pattern: "攻击", Enabled: true}}
	v1, err := rs.Save(ctx(t), good)
	require.NoError(t, err)

	bad := []rules.Definition{
		{ID: "kw-2", Kind: rules.KindKeyword, Pattern: "新词", Enabled: true},
		{ID: "re-bad", Kind: rules.KindRegex, Pattern: `(?<=x)y`, Enabled: true}, // RE2 不支持后行断言
		{ID: "kw-2", Kind: rules.KindKeyword, Pattern: "重复", Enabled: true},
	}
	_, err = rs.Save(ctx(t), bad)
	require.Error(t, err)

	var verr *store.RuleValidationError
	require.ErrorAs(t, err, &verr)
	assert.GreaterOrEqual(t, len(verr.Errors), 2, "应返回全部校验错误，而不是只返回第一个")
	assert.Contains(t, err.Error(), "re-bad")

	// 拒绝写入：规则与版本都保持不变。
	v, got, err := rs.Load(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, v1, v)
	assert.Equal(t, good, got)
}

func TestRuleStore_Save在同一事务内发出通知且载荷不含规则内容(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)

	conn, err := s.DialNotify(ctx(t), store.RulesChannel)
	require.NoError(t, err)
	defer conn.Close()

	// 非法规则被拒绝，不得发出通知。
	_, err = rs.Save(ctx(t), []rules.Definition{{ID: "bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true}})
	require.Error(t, err)

	const sentinel = "SENTINEL-RAW-7f3a"
	v, err := rs.Save(ctx(t), []rules.Definition{{ID: "kw-1", Kind: rules.KindKeyword, Pattern: sentinel, Enabled: true}})
	require.NoError(t, err)

	waitCtx, cancel := context.WithTimeout(ctx(t), 5*time.Second)
	defer cancel()
	payload, err := conn.WaitForNotification(waitCtx)
	require.NoError(t, err, "第一条通知应来自成功的保存，而不是被拒绝的保存")

	var change store.RuleChange
	require.NoError(t, json.Unmarshal([]byte(payload), &change))
	assert.Equal(t, "rules", change.Scope)
	assert.Equal(t, v, change.Version)
	assert.NotContains(t, payload, sentinel, "通知载荷只含变更范围与版本，不含规则内容")
	assert.NotContains(t, payload, "kw-1")
}
