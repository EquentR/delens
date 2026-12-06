//go:build integration

package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/secrets"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func testCipher(t *testing.T) *secrets.Cipher {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	c, err := secrets.New(key)
	require.NoError(t, err)
	return c
}

func TestUpstreamAccounts_MultiAccountCRUDTriStateCredentialAndNotify(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	ups := store.NewUpstreamStore(s, testCipher(t))
	next, none := listenAll(t, s)

	c := ctx(t)
	cred1 := "secret-s1-primary"
	cred2 := "secret-s1-backup"
	credD := "secret-dc-primary"

	a1, err := ups.Create(c, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolSystemOne,
		Name:       "主节点-杭州",
		BaseURL:    "https://s1-a.example.test/v1/systemone",
		TimeoutMS:  5000,
		Model:      "jev-fast",
		Priority:   100,
		Weight:     3,
		Enabled:    true,
		Credential: &cred1,
	})
	require.NoError(t, err)
	assert.True(t, a1.ID > 0)
	assert.True(t, a1.HasCredential)
	assert.Equal(t, "upstreams", next().Scope)

	a2, err := ups.Create(c, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolSystemOne,
		Name:       "备节点-上海",
		BaseURL:    "https://s1-b.example.test/v1/systemone",
		TimeoutMS:  8000,
		Model:      "",
		Priority:   10,
		Weight:     1,
		Enabled:    false,
		Credential: &cred2,
	})
	require.NoError(t, err)
	assert.Equal(t, "upstreams", next().Scope)

	_, err = ups.Create(c, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolDecisions,
		Name:       "Decisions-主",
		BaseURL:    "https://dc.example.test/v1/decisions",
		TimeoutMS:  6000,
		Model:      "gpt-6-prod",
		Priority:   50,
		Weight:     2,
		Enabled:    true,
		Credential: &credD,
	})
	require.NoError(t, err)
	assert.Equal(t, "upstreams", next().Scope)

	// 同协议重名拒绝，且不发出通知。
	_, err = ups.Create(c, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolSystemOne,
		Name:       "主节点-杭州",
		BaseURL:    "https://dup.example.test/v1/systemone",
		Priority:   1,
		Weight:     1,
		Enabled:    true,
		Credential: &cred1,
	})
	require.ErrorIs(t, err, store.ErrUpstreamAccountNameExists)
	assert.True(t, none())

	// 列表按 protocol ASC, priority DESC, id ASC 排序，且不含凭证字段。
	list, err := ups.List(c)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, []string{"Decisions-主", "主节点-杭州", "备节点-上海"}, []string{list[0].Name, list[1].Name, list[2].Name})

	// EffectiveAccounts 返回全量解密结果。
	effs, err := ups.EffectiveAccounts(c)
	require.NoError(t, err)
	require.Len(t, effs, 3)
	assert.Equal(t, credD, effs[0].Credential)
	assert.Equal(t, cred1, effs[1].Credential)
	assert.Equal(t, cred2, effs[2].Credential)

	// 库中必须以加密密文落库，不得出现明文。
	var hexCipher string
	require.NoError(t, s.DB.Raw(`SELECT encode(credential_ciphertext, 'hex') FROM upstream_accounts WHERE id = ?`, a1.ID).Scan(&hexCipher).Error)
	assert.NotEmpty(t, hexCipher)
	assert.NotContains(t, hexCipher, "secret")

	// Update: 跨协议修改必须明确返回 ErrUpstreamProtocolMismatch。
	_, err = ups.Update(c, a1.ID, store.UpstreamAccountInput{
		Protocol:  domain.ProtocolDecisions,
		Name:      "跨协议错误",
		BaseURL:   "https://s1-a2.example.test/v1/systemone",
		TimeoutMS: 4500,
		Priority:  200,
		Weight:    5,
		Enabled:   true,
	})
	require.ErrorIs(t, err, store.ErrUpstreamProtocolMismatch)

	// Update: nil 保留凭证，timeout_ms=120000 边界合法。
	_, err = ups.Update(c, a1.ID, store.UpstreamAccountInput{
		Protocol:  domain.ProtocolSystemOne,
		Name:      "主节点-杭州-改",
		BaseURL:   "https://s1-a2.example.test/v1/systemone",
		TimeoutMS: 120000,
		Model:     "jev-latest",
		Priority:  200,
		Weight:    5,
		Enabled:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "upstreams", next().Scope)

	eff1, err := ups.EffectiveAccount(c, a1.ID)
	require.NoError(t, err)
	assert.Equal(t, cred1, eff1.Credential, "Credential 为 nil 时应保留既有凭证")
	assert.Equal(t, "jev-latest", eff1.Model)
	assert.Equal(t, 200, eff1.Priority)

	emptyCred := ""
	updated, err := ups.Update(c, a2.ID, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolSystemOne,
		Name:       "备节点-上海",
		BaseURL:    "https://s1-b.example.test/v1/systemone",
		TimeoutMS:  8000,
		Priority:   10,
		Weight:     1,
		Enabled:    true,
		Credential: &emptyCred,
	})
	require.NoError(t, err)
	assert.False(t, updated.HasCredential)
	assert.Equal(t, "upstreams", next().Scope)

	// SetEnabled 切换启停状态并发送通知。
	toggled, err := ups.SetEnabled(c, a1.ID, false)
	require.NoError(t, err)
	assert.False(t, toggled.Enabled)
	assert.Equal(t, "upstreams", next().Scope)

	// Delete 删除并发送通知，不存在则返回 ErrUpstreamAccountNotFound。
	require.NoError(t, ups.Delete(c, a2.ID))
	assert.Equal(t, "upstreams", next().Scope)
	require.ErrorIs(t, ups.Delete(c, a2.ID), store.ErrUpstreamAccountNotFound)
}

func TestUpstreamAccounts_MigrationPreservesLegacyUpstreamConfigsAndReEncryptsOnUpdate(t *testing.T) {
	// 确认在当前迁移版本下创建库后手工模拟旧密文迁移语义（或者测试 MigrateDownAll + MigrateUp），
	// 先验证 MigrateUp -> MigrateDownAll -> MigrateUp 往返。
	s := storetest.NewMigratedStore(t)
	c := ctx(t)

	assert.True(t, tableExists(t, s, "upstream_accounts"))
	assert.False(t, tableExists(t, s, "upstream_configs"))

	for tableExists(t, s, "upstream_accounts") {
		require.NoError(t, store.MigrateDown(c, s))
	}
	assert.False(t, tableExists(t, s, "upstream_accounts"))
	assert.True(t, tableExists(t, s, "upstream_configs"))

	// 在旧表写入一条带旧 AAD（delens/upstream/systemone/v1）的记录，再升级到 00017 验证无损迁移。
	cipher := testCipher(t)
	legacyCT, err := cipher.Encrypt("delens/upstream/systemone/v1", []byte("legacy-secret-token"))
	require.NoError(t, err)
	require.NoError(t, s.DB.Exec(
		`INSERT INTO upstream_configs (protocol, base_url, timeout_ms, default_model, credential_ciphertext, key_version) VALUES (?, ?, ?, ?, ?, ?)`,
		"systemone", "https://legacy.example.test/v1/systemone", 7000, "jev-legacy", legacyCT, 1,
	).Error)

	require.NoError(t, store.MigrateUp(c, s))
	assert.True(t, tableExists(t, s, "upstream_accounts"))
	assert.False(t, tableExists(t, s, "upstream_configs"))

	ups := store.NewUpstreamStore(s, cipher)
	effs, err := ups.EffectiveAccounts(c)
	require.NoError(t, err)
	require.Len(t, effs, 1)
	assert.Equal(t, "default", effs[0].Name)
	assert.Equal(t, "legacy-secret-token", effs[0].Credential)
	assert.Equal(t, "jev-legacy", effs[0].Model)
	assert.Equal(t, 7000, effs[0].TimeoutMS)

	// 更新同一条记录（换新密钥）应改用新 AAD 并清除 legacy_protocol_aad 标记。
	newCred := "migrated-new-secret"
	_, err = ups.Update(c, effs[0].ID, store.UpstreamAccountInput{
		Protocol:   domain.ProtocolSystemOne,
		Name:       effs[0].Name,
		BaseURL:    effs[0].BaseURL,
		TimeoutMS:  effs[0].TimeoutMS,
		Model:      effs[0].Model,
		Priority:   effs[0].Priority,
		Weight:     effs[0].Weight,
		Enabled:    true,
		Credential: &newCred,
	})
	require.NoError(t, err)
	var legacyFlag bool
	require.NoError(t, s.DB.Raw(`SELECT legacy_protocol_aad FROM upstream_accounts WHERE id = ?`, effs[0].ID).Scan(&legacyFlag).Error)
	assert.False(t, legacyFlag)

	effAfter, err := ups.EffectiveAccount(c, effs[0].ID)
	require.NoError(t, err)
	assert.Equal(t, newCred, effAfter.Credential)
}
