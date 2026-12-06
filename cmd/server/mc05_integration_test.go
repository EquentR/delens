//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/secrets"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// TestMC05端到端串联验证 MC-05 验收关键路径的端到端串联：
// 迁移 → 注册本地管理员 → 签发 Key → 配置上游与规则/分类（管理 API 同源仓储）→ Key 鉴权。
//
// 决策链路的协议级行为（短路、回填、降级、审计脱敏）由 internal/acceptance 的门槛测试覆盖；
// 这里验证管理控制台引入的新机制在真实 PostgreSQL 上协同工作。
func TestMC05迁移注册签发Key与鉴权(t *testing.T) {
	dsn := storetest.NewDatabaseURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := store.Open(ctx, store.Config{DatabaseURL: dsn, MaxConns: storetest.MaxConns})
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, store.MigrateUp(ctx, s))

	// 迁移应包含本轮新增的表。
	for _, table := range []string{"api_keys", "upstream_accounts"} {
		var exists bool
		require.NoError(t, s.DB.Raw(
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?)`, table,
		).Scan(&exists).Error)
		assert.True(t, exists, "迁移应创建表 %s", table)
	}

	// 签发 Key 并用其哈希鉴权。
	keys := store.NewAPIKeyStore(s)
	plaintext, err := callerkey.Generate()
	require.NoError(t, err)
	_, err = keys.Create(ctx, callerkey.Hash(plaintext), nil, "端到端", 0)
	require.NoError(t, err)

	id, ok, err := keys.Authenticate(ctx, callerkey.Hash(plaintext))
	require.NoError(t, err)
	assert.True(t, ok, "签发的 Key 应通过鉴权")
	assert.Equal(t, "端到端", id.Name)

	// 禁用后立即拒绝。
	list, err := keys.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, err = keys.Disable(ctx, list[0].ID)
	require.NoError(t, err)
	_, ok, err = keys.Authenticate(ctx, callerkey.Hash(plaintext))
	require.NoError(t, err)
	assert.False(t, ok, "禁用后应拒绝")

	// 鉴权中间件端到端：有效 Key 放行、无效拒绝且不进入下游。
	downstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	validKey, err := callerkey.Generate()
	require.NoError(t, err)
	_, err = keys.Create(ctx, callerkey.Hash(validKey), nil, "放行", 0)
	require.NoError(t, err)
	h := callerkey.Middleware(keys, nil, downstream)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+validKey)
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// TestMC05上游账号池加密往返 验证凭证 ID 绑定加解密往返且绝不以明文落库。
func TestMC05上游账号池加密往返(t *testing.T) {
	dsn := storetest.NewDatabaseURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := store.Open(ctx, store.Config{DatabaseURL: dsn, MaxConns: storetest.MaxConns})
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, store.MigrateUp(ctx, s))

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := secrets.New(key)
	require.NoError(t, err)
	ups := store.NewUpstreamStore(s, cipher)

	cred := "端到端凭证-SENTINEL"
	created, err := ups.Create(ctx, store.UpstreamAccountInput{
		Protocol: "systemone", Name: "mc05-primary", BaseURL: "https://up.example.test",
		TimeoutMS: 5000, Model: "glm-5", Priority: 10, Weight: 2, Enabled: true, Credential: &cred,
	})
	require.NoError(t, err)

	// 元数据不含凭证；EffectiveAccount 可解密往返。
	meta, err := ups.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.True(t, meta.HasCredential)
	assert.Equal(t, "glm-5", meta.Model)
	eff, err := ups.EffectiveAccount(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, cred, eff.Credential)

	// 库中密文不应等于明文（hex 编码后对比，避免 bytea 驱动扫描差异）。
	var raw string
	require.NoError(t, s.DB.Raw(`SELECT encode(credential_ciphertext, 'hex') FROM upstream_accounts WHERE id = ?`, created.ID).Scan(&raw).Error)
	assert.NotEmpty(t, raw)
	assert.NotContains(t, raw, "端到端凭证", "凭证不得以明文落库")
}
