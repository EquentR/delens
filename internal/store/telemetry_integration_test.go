//go:build integration

package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/secrets"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestTelemetryStore_保存解密脱敏与AAD隔离(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cipher := testCipher(t)
	ts := store.NewTelemetryStore(s, cipher)
	next, none := listenAll(t, s)
	c := ctx(t)

	// 初始默认值。
	view, err := ts.Get(c)
	require.NoError(t, err)
	assert.Equal(t, store.TelemetryModeDisabled, view.Mode)
	assert.Equal(t, store.TelemetryScopeHitOnly, view.ExportScope)
	assert.True(t, view.IncludePayloads)
	assert.Equal(t, store.DefaultTelemetryMaxPayloadBytes, view.MaxPayloadBytes)
	assert.False(t, view.HasLangfuseSecret)
	assert.Empty(t, view.OTLPHeaderNames)

	// 保存 OTLP 配置与加密 Headers。
	authHeader := "Bearer tok-1"
	xKey := "k-9"
	saved, err := ts.Save(c, store.TelemetryInput{
		Mode:            store.TelemetryModeOTLP,
		ExportScope:     store.TelemetryScopeAll,
		IncludePayloads: true,
		MaxPayloadBytes: 131072,
		OTLPEndpoint:    "https://otel.example.test:4318",
		OTLPSignal:      store.OTLPSignalTraces,
		OTLPEncoding:    store.OTLPEncodingProtobuf,
		OTLPHeaders: map[string]*string{
			"Authorization": &authHeader,
			"X-API-Key":     &xKey,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "telemetry", next().Scope)
	none()
	assert.Equal(t, []string{"Authorization", "X-API-Key"}, saved.OTLPHeaderNames)

	// 局部更新 Headers：保留 Authorization（传 nil），移除 X-API-Key（未传），新增 X-Env。
	xEnv := "prod"
	saved, err = ts.Save(c, store.TelemetryInput{
		Mode:            store.TelemetryModeOTLP,
		ExportScope:     store.TelemetryScopeHitOnly,
		IncludePayloads: false,
		MaxPayloadBytes: 131072,
		OTLPEndpoint:    "https://otel.example.test:4318",
		OTLPSignal:      store.OTLPSignalLogs,
		OTLPEncoding:    store.OTLPEncodingJSON,
		OTLPHeaders: map[string]*string{
			"Authorization": nil,
			"X-Env":         &xEnv,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "telemetry", next().Scope)
	assert.Equal(t, []string{"Authorization", "X-Env"}, saved.OTLPHeaderNames)

	eff, err := ts.GetEffective(c)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"Authorization": "Bearer tok-1",
		"X-Env":         "prod",
	}, eff.OTLPHeaders)

	// 切换到 Langfuse，测试 Secret 加密保存、留空保留与显式清空。
	lfSecret := "sk-lf-secret"
	saved, err = ts.Save(c, store.TelemetryInput{
		Mode:                 store.TelemetryModeLangfuse,
		ExportScope:          store.TelemetryScopeHitOnly,
		IncludePayloads:      true,
		MaxPayloadBytes:      store.DefaultTelemetryMaxPayloadBytes,
		LangfuseBaseURL:      "https://cloud.langfuse.com",
		LangfusePublicKey:    "pk-lf-pub",
		LangfuseSecretKey:    &lfSecret,
		LangfuseExportScores: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "telemetry", next().Scope)
	assert.True(t, saved.HasLangfuseSecret)

	// 传 nil 保留已有 secret_key。
	saved, err = ts.Save(c, store.TelemetryInput{
		Mode:                 store.TelemetryModeLangfuse,
		ExportScope:          store.TelemetryScopeAll,
		IncludePayloads:      true,
		MaxPayloadBytes:      store.DefaultTelemetryMaxPayloadBytes,
		LangfuseBaseURL:      "https://cloud.langfuse.com",
		LangfusePublicKey:    "pk-lf-pub-2",
		LangfuseSecretKey:    nil,
		LangfuseExportScores: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "telemetry", next().Scope)
	assert.True(t, saved.HasLangfuseSecret)

	eff, err = ts.GetEffective(c)
	require.NoError(t, err)
	assert.Equal(t, "sk-lf-secret", eff.LangfuseSecretKey)

	// 错误密钥解密失败（不回传明文，返回 ErrDecrypt）。
	otherKey := make([]byte, 32)
	otherCipher, err := secrets.New(otherKey)
	require.NoError(t, err)
	_, err = store.NewTelemetryStore(s, otherCipher).GetEffective(c)
	assert.ErrorIs(t, err, secrets.ErrDecrypt)

	// 禁用并显式清除密钥。
	empty := ""
	saved, err = ts.Save(c, store.TelemetryInput{
		Mode:              store.TelemetryModeDisabled,
		ExportScope:       store.TelemetryScopeHitOnly,
		IncludePayloads:   true,
		MaxPayloadBytes:   store.DefaultTelemetryMaxPayloadBytes,
		OTLPHeaders:       map[string]*string{},
		LangfuseSecretKey: &empty,
	})
	require.NoError(t, err)
	assert.Equal(t, "telemetry", next().Scope)
	assert.False(t, saved.HasLangfuseSecret)
	assert.Empty(t, saved.OTLPHeaderNames)
}
