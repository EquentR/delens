package telemetry_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/telemetry"
)

func TestNormalizeTraceID_格式与确定性映射(t *testing.T) {
	// 32 位 hex 直接转小写使用。
	hex32, b16 := telemetry.NormalizeTraceID("4BF92F3577B34DA6A3CE929D0E0E4736")
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", hex32)
	assert.Len(t, b16, 16)
	assert.Equal(t, byte(0x4b), b16[0])

	// 非 32 位 hex 的合法 X-Request-Id 确定性映射为 32 位 hex。
	h1, b1 := telemetry.NormalizeTraceID("req-custom-123")
	h2, b2 := telemetry.NormalizeTraceID("req-custom-123")
	assert.Len(t, h1, 32)
	assert.Equal(t, h1, h2)
	assert.Equal(t, b1, b2)

	h3, _ := telemetry.NormalizeTraceID("req-custom-456")
	assert.NotEqual(t, h1, h3)

	// 空值生成随机 32 位 hex。
	empty1, _ := telemetry.NormalizeTraceID("")
	empty2, _ := telemetry.NormalizeTraceID("")
	assert.Len(t, empty1, 32)
	assert.Len(t, empty2, 32)
	assert.NotEqual(t, empty1, empty2)
}

func TestTruncateUTF8_多字节安全截断(t *testing.T) {
	raw := []byte("你好世界-hello")
	s, trunc := telemetry.TruncateUTF8(raw, 7) // "你好" 为 6 字节，"世" 的第 1 字节在第 7 字节被切掉
	assert.True(t, trunc)
	assert.Equal(t, "你好", s)

	s2, trunc2 := telemetry.TruncateUTF8(raw, 100)
	assert.False(t, trunc2)
	assert.Equal(t, string(raw), s2)

	// 超过 256 KiB 默认截断上限。
	big := []byte(strings.Repeat("a", 300*1024))
	s3, trunc3 := telemetry.TruncateUTF8(big, telemetry.DefaultMaxPayloadBytes)
	assert.True(t, trunc3)
	assert.Len(t, s3, telemetry.DefaultMaxPayloadBytes)

	// 含非法 UTF-8 字节（未超限与超限）均应清洗为合法 UTF-8，且不在首个非法字节处剥空。
	rawBin := []byte{0xff, 'a', 'b', 'c', 0xfe, 'd', 'e', 'f'}
	cleanSmall, truncSmall := telemetry.TruncateUTF8(rawBin, 100)
	assert.False(t, truncSmall)
	assert.Equal(t, "?abc?def", cleanSmall)

	rawLargeBin := append([]byte{0xff, 'x', 'y'}, make([]byte, 300*1024)...)
	for i := 3; i < len(rawLargeBin); i++ {
		rawLargeBin[i] = 'z'
	}
	cleanBig, truncBig := telemetry.TruncateUTF8(rawLargeBin, telemetry.DefaultMaxPayloadBytes)
	assert.True(t, truncBig)
	assert.Len(t, cleanBig, telemetry.DefaultMaxPayloadBytes)
	assert.True(t, strings.HasPrefix(cleanBig, "?xyzzz"))
}

func TestShouldExport_过滤范围语义(t *testing.T) {
	hitEv := audit.Event{RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierLong}
	triggeredShortState := audit.Event{
		RouteState:      domain.RouteMissSampledUpstream,
		QuestionResults: []audit.QuestionResult{{Code: "fraud", Triggered: true}},
	}
	missEv := audit.Event{RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort}

	assert.False(t, telemetry.ShouldExport(telemetry.ModeDisabled, telemetry.ScopeAll, hitEv))
	assert.True(t, telemetry.ShouldExport(telemetry.ModeOTLP, telemetry.ScopeHitOnly, hitEv))
	assert.True(t, telemetry.ShouldExport(telemetry.ModeLangfuse, telemetry.ScopeHitOnly, triggeredShortState))
	assert.False(t, telemetry.ShouldExport(telemetry.ModeOTLP, telemetry.ScopeHitOnly, missEv))
	assert.True(t, telemetry.ShouldExport(telemetry.ModeOTLP, telemetry.ScopeAll, missEv))
}

func TestResolveEndpoints(t *testing.T) {
	assert.Equal(t, "https://otel.local:4318/v1/traces", telemetry.ResolveOTLPEndpoint("https://otel.local:4318", telemetry.SignalTraces))
	assert.Equal(t, "https://otel.local:4318/v1/logs", telemetry.ResolveOTLPEndpoint("https://otel.local:4318/", telemetry.SignalLogs))
	assert.Equal(t, "https://otel.local:4318/custom/v1/traces", telemetry.ResolveOTLPEndpoint("https://otel.local:4318/custom/v1/traces", telemetry.SignalTraces))

	assert.Equal(t, "https://cloud.langfuse.com/api/public/otel/v1/traces", telemetry.ResolveLangfuseTracesURL("https://cloud.langfuse.com/"))
	assert.Equal(t, "https://cloud.langfuse.com/api/public/scores", telemetry.ResolveLangfuseScoresURL("https://cloud.langfuse.com/"))

	_, err := telemetry.NewSpanID()
	require.NoError(t, err)
}
