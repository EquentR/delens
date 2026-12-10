package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/store"
)

func strPtr(s string) *string { return &s }

func TestValidateTelemetryInput_模式与字段校验(t *testing.T) {
	t.Run("disabled 模式无需端点", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:        store.TelemetryModeDisabled,
			ExportScope: store.TelemetryScopeHitOnly,
		}, false, false)
		require.NoError(t, err)
	})

	t.Run("非法模式与范围被拒绝", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:        "unknown",
			ExportScope: "weird",
		}, false, false)
		require.Error(t, err)
	})

	t.Run("otlp 模式校验 URL 与 Header", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeAll,
			OTLPEndpoint: "ftp://collector.local",
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeAll,
			OTLPEndpoint: "https://collector.local:4318",
			OTLPSignal:   store.OTLPSignalTraces,
			OTLPEncoding: store.OTLPEncodingProtobuf,
			OTLPHeaders: map[string]*string{
				"Bad Header": strPtr("v"),
			},
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeAll,
			OTLPEndpoint: "https://collector.local:4318",
			OTLPSignal:   store.OTLPSignalLogs,
			OTLPEncoding: store.OTLPEncodingJSON,
			OTLPHeaders: map[string]*string{
				"Authorization": strPtr("Bearer tok"),
			},
		}, false, false)
		require.NoError(t, err)
	})

	t.Run("langfuse 模式校验 URL 公钥与私钥存在性", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:              store.TelemetryModeLangfuse,
			ExportScope:       store.TelemetryScopeHitOnly,
			LangfuseBaseURL:   "https://cloud.langfuse.com",
			LangfusePublicKey: "pk-lf-1",
		}, false, false)
		require.Error(t, err, "无已有密钥且未传新密钥时应拒绝")

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:              store.TelemetryModeLangfuse,
			ExportScope:       store.TelemetryScopeHitOnly,
			LangfuseBaseURL:   "https://cloud.langfuse.com",
			LangfusePublicKey: "pk-lf-1",
		}, false, true)
		require.NoError(t, err, "已有密钥且未传新密钥(nil)时应放行")

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:              store.TelemetryModeLangfuse,
			ExportScope:       store.TelemetryScopeHitOnly,
			LangfuseBaseURL:   "https://cloud.langfuse.com",
			LangfusePublicKey: "pk-lf-1",
			LangfuseSecretKey: strPtr("sk-lf-1"),
		}, false, false)
		require.NoError(t, err)
	})

	t.Run("max_payload_bytes 范围校验", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:            store.TelemetryModeDisabled,
			ExportScope:     store.TelemetryScopeHitOnly,
			MaxPayloadBytes: 512,
		}, false, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max_payload_bytes")
	})

	t.Run("URL 禁止 userinfo 或空主机，Header 禁止大小写重复、CRLF 与保留头", func(t *testing.T) {
		err := store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeHitOnly,
			OTLPEndpoint: "https://user:pass@collector.local:4318",
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeHitOnly,
			OTLPEndpoint: "http://:4318",
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeHitOnly,
			OTLPEndpoint: "https://collector.local:4318",
			OTLPHeaders: map[string]*string{
				"X-Key": strPtr("1"),
				"x-key": strPtr("2"),
			},
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeHitOnly,
			OTLPEndpoint: "https://collector.local:4318",
			OTLPHeaders: map[string]*string{
				"X-Custom": strPtr("bad\r\nInjected: 1"),
			},
		}, false, false)
		require.Error(t, err)

		err = store.ValidateTelemetryInput(store.TelemetryInput{
			Mode:         store.TelemetryModeOTLP,
			ExportScope:  store.TelemetryScopeHitOnly,
			OTLPEndpoint: "https://collector.local:4318",
			OTLPHeaders: map[string]*string{
				"Content-Type": strPtr("text/plain"),
			},
		}, false, false)
		require.Error(t, err)
	})
}
