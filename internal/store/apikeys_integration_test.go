//go:build integration

package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestAPIKeyStore_创建列表禁用与鉴权(t *testing.T) {
	s := storetest.NewStore(t)
	require.NoError(t, store.MigrateUp(ctx(t), s))
	ks := store.NewAPIKeyStore(s)

	key, err := callerkey.Generate()
	require.NoError(t, err)
	hash := callerkey.Hash(key)

	created, err := ks.Create(ctx(t), hash, nil, "测试密钥", 0)
	require.NoError(t, err)
	assert.Equal(t, "测试密钥", created.Name)
	assert.Equal(t, store.APIKeyActive, created.Status)
	assert.Nil(t, created.DisabledAt)

	// 鉴权：active 密钥通过并返回 ID 与名称。
	id, ok, err := ks.Authenticate(ctx(t), hash)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, created.ID, id.ID)
	assert.Equal(t, "测试密钥", id.Name)

	// 列表包含该密钥且不含哈希。
	list, err := ks.List(ctx(t))
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, created.ID, list[0].ID)

	// 禁用后鉴权拒绝；禁用幂等。
	disabled, err := ks.Disable(ctx(t), created.ID)
	require.NoError(t, err)
	assert.Equal(t, store.APIKeyDisabled, disabled.Status)
	assert.NotNil(t, disabled.DisabledAt)

	_, ok, err = ks.Authenticate(ctx(t), hash)
	require.NoError(t, err)
	assert.False(t, ok)

	again, err := ks.Disable(ctx(t), created.ID)
	require.NoError(t, err)
	assert.Equal(t, disabled.DisabledAt, again.DisabledAt, "重复禁用不应改变首次禁用时间")

	// 不存在的密钥。
	_, err = ks.Disable(ctx(t), 99999)
	assert.ErrorIs(t, err, store.ErrAPIKeyNotFound)

	other, err := callerkey.Generate()
	require.NoError(t, err)
	_, ok, err = ks.Authenticate(ctx(t), callerkey.Hash(other))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestAPIKeyStore_密钥哈希唯一(t *testing.T) {
	s := storetest.NewStore(t)
	require.NoError(t, store.MigrateUp(ctx(t), s))
	ks := store.NewAPIKeyStore(s)

	key, err := callerkey.Generate()
	require.NoError(t, err)
	_, err = ks.Create(ctx(t), callerkey.Hash(key), nil, "第一个", 0)
	require.NoError(t, err)
	_, err = ks.Create(ctx(t), callerkey.Hash(key), nil, "重复", 0)
	assert.Error(t, err, "相同哈希不得重复入库")
}
