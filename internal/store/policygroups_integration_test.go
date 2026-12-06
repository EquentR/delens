//go:build integration

package store_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestPolicyGroups_CRUDInUseAndAPIKeyBindingAndAuditFilter(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	c := ctx(t)

	next, none := listenAll(t, s)
	cs := store.NewCategoryStore(s)
	_, err := cs.Create(c, risk.Category{
		Code: "fraud_risk", Name: "欺诈", Criteria: "判别欺诈",
		Enabled: true, Inject: true, Priority: 10, Degrade: risk.DegradeOpen, Kind: domain.KindBinary,
	})
	require.NoError(t, err)
	assert.Equal(t, "categories", next().Scope)

	pgs := store.NewPolicyGroupStore(s)
	rate := 0.25
	subset := []string{"fraud_risk"}
	emptyCats := []string{}
	badCats := []string{"missing_cat"}

	// 非法输入与未知分类拒绝，不触发通知。
	for _, invalid := range []store.PolicyGroupInput{
		{Name: "   "},
		{Name: "NaN采样", BlindSampleRate: func() *float64 { v := math.NaN(); return &v }()},
		{Name: "正无穷", BlindSampleRate: func() *float64 { v := math.Inf(1); return &v }()},
		{Name: "负无穷", BlindSampleRate: func() *float64 { v := math.Inf(-1); return &v }()},
		{Name: "负采样", BlindSampleRate: func() *float64 { v := -0.1; return &v }()},
		{Name: "超限采样", BlindSampleRate: func() *float64 { v := 1.1; return &v }()},
		{Name: "空分类项", CategoryCodes: &[]string{""}},
	} {
		_, err = pgs.Create(c, invalid)
		require.ErrorIs(t, err, store.ErrInvalidPolicyGroup)
		assert.True(t, none())
	}

	_, err = pgs.Create(c, store.PolicyGroupInput{
		Name:          "坏分类",
		CategoryCodes: &badCats,
	})
	require.Error(t, err)
	var catErr *store.ErrPolicyGroupUnknownCategories
	require.ErrorAs(t, err, &catErr)
	assert.Equal(t, []string{"missing_cat"}, catErr.Missing)
	assert.True(t, none())

	// 创建：覆写全部三项。
	g1, err := pgs.Create(c, store.PolicyGroupInput{
		Name:            "严格金融组",
		Description:     "仅注 fraud_risk 且全量替换",
		InjectionMode:   domain.InjectionModeReplace,
		CategoryCodes:   &subset,
		BlindSampleRate: &rate,
	})
	require.NoError(t, err)
	assert.Equal(t, "policy_groups", next().Scope)
	assert.Equal(t, domain.InjectionModeReplace, g1.InjectionMode)
	require.NotNil(t, g1.CategoryCodes)
	assert.Equal(t, []string{"fraud_risk"}, *g1.CategoryCodes)
	require.NotNil(t, g1.BlindSampleRate)
	assert.InDelta(t, 0.25, *g1.BlindSampleRate, 1e-9)

	// 重名冲突。
	_, err = pgs.Create(c, store.PolicyGroupInput{Name: "严格金融组"})
	require.ErrorIs(t, err, store.ErrPolicyGroupNameExists)
	assert.True(t, none())

	// 创建空数组子集组与全继承组。
	g2, err := pgs.Create(c, store.PolicyGroupInput{
		Name:          "纯短路观察组",
		CategoryCodes: &emptyCats,
	})
	require.NoError(t, err)
	assert.Equal(t, "policy_groups", next().Scope)
	require.NotNil(t, g2.CategoryCodes)
	assert.Empty(t, *g2.CategoryCodes)
	assert.Nil(t, g2.BlindSampleRate)

	// ConfigStore.Load 必须带出所有 PolicyGroups。
	cfgState, err := store.NewConfigStore(s).Load(c)
	require.NoError(t, err)
	require.Len(t, cfgState.Config.PolicyGroups, 2)

	// API Key 绑定策略组、认证携带 Identity，且被引用时禁止删除策略组。
	ks := store.NewAPIKeyStore(s)
	rawKey, err := callerkey.Generate()
	require.NoError(t, err)
	createdKey, err := ks.CreateWithPolicyGroup(c, callerkey.Hash(rawKey), nil, "风控Key-1", 0, &g1.ID)
	require.NoError(t, err)
	require.NotNil(t, createdKey.PolicyGroupID)
	assert.Equal(t, g1.ID, *createdKey.PolicyGroupID)

	id, ok, err := ks.Authenticate(c, callerkey.Hash(rawKey))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, createdKey.ID, id.ID)
	assert.Equal(t, "风控Key-1", id.Name)
	require.NotNil(t, id.PolicyGroupID)
	assert.Equal(t, g1.ID, *id.PolicyGroupID)

	keysList, err := ks.List(c)
	require.NoError(t, err)
	require.Len(t, keysList, 1)
	assert.Equal(t, "严格金融组", keysList[0].PolicyGroupName)

	// 引用中的策略组拒绝删除。
	err = pgs.Delete(c, g1.ID)
	var inUse *store.ErrPolicyGroupInUse
	require.ErrorAs(t, err, &inUse)
	assert.Equal(t, []string{"风控Key-1"}, inUse.KeyNames)

	// 解绑后再更新/删除。
	unbound, err := ks.SetPolicyGroup(c, createdKey.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, unbound.PolicyGroupID)

	idAfter, ok, err := ks.Authenticate(c, callerkey.Hash(rawKey))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Nil(t, idAfter.PolicyGroupID)

	// Update 更新为 nil（继承分类）。
	updated, err := pgs.Update(c, g2.ID, store.PolicyGroupInput{
		Name:          "全继承改",
		InjectionMode: domain.InjectionModeAppend,
		CategoryCodes: nil,
	})
	require.NoError(t, err)
	assert.Nil(t, updated.CategoryCodes)
	assert.Equal(t, "policy_groups", next().Scope)

	require.NoError(t, pgs.Delete(c, g1.ID))
	assert.Equal(t, "policy_groups", next().Scope)

	// 空名 Key 绑定策略组时，删除提示用 #ID 兜底，不出现空冒号。
	rawUnnamed, err := callerkey.Generate()
	require.NoError(t, err)
	unnamedKey, err := ks.CreateWithPolicyGroup(c, callerkey.Hash(rawUnnamed), nil, "", 0, &g2.ID)
	require.NoError(t, err)
	err = pgs.Delete(c, g2.ID)
	var inUseEmpty *store.ErrPolicyGroupInUse
	require.ErrorAs(t, err, &inUseEmpty)
	assert.Contains(t, inUseEmpty.Error(), "#")
	require.NoError(t, ks.Delete(c, unnamedKey.ID))

	// 写入审计事件后即使删除该 API Key，审计表仍保留 api_key_id 与 api_key_name 快照并支持过滤查询。
	sink := audit.NewGormSink(s.DB)
	otherKeyID := int64(9999)
	require.NoError(t, sink.WriteBatch(c, []audit.Event{
		{
			TraceID: "tr-k1", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteHitUpstream,
			APIKeyID: &createdKey.ID, APIKeyName: "风控Key-1", RetentionTier: audit.TierLong,
		},
		{
			TraceID: "tr-k2", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass,
			APIKeyID: &otherKeyID, APIKeyName: "风控Key-2", RetentionTier: audit.TierShort,
		},
	}))

	require.NoError(t, ks.Delete(c, createdKey.ID))

	as := store.NewAuditStore(s)
	events, hasMore, err := as.Query(c, store.AuditQuery{APIKeyID: &createdKey.ID})
	require.NoError(t, err)
	assert.False(t, hasMore)
	require.Len(t, events, 1)
	assert.Equal(t, "tr-k1", events[0].TraceID)
	require.NotNil(t, events[0].APIKeyID)
	assert.Equal(t, createdKey.ID, *events[0].APIKeyID)
	assert.Equal(t, "风控Key-1", events[0].APIKeyName)
}
