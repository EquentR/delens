package router_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter/adaptertest/fakeadapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/router"
	"github.com/EquentR/delens/internal/telemetry"
	"github.com/EquentR/delens/internal/upstream"
)

type memTelemetryExporter struct {
	mu        sync.Mutex
	envelopes []telemetry.Envelope
}

func (m *memTelemetryExporter) Emit(env telemetry.Envelope) {
	m.mu.Lock()
	m.envelopes = append(m.envelopes, env)
	m.mu.Unlock()
}

func (m *memTelemetryExporter) all() []telemetry.Envelope {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]telemetry.Envelope(nil), m.envelopes...)
}

func TestRouter_TelemetryEnvelope携带原请求与上游注入载荷(t *testing.T) {
	ad := testAdapter{fakeadapter.New(fakeadapter.Faults{})}
	rt, err := router.New(router.Config{})
	require.NoError(t, err)
	holder := newSnapshots(t)

	// 1. 短路放行：不调用上游，UpstreamCalled=false。
	parsedMiss, err := ad.Parse(requestBody("clean content", defaultQuestions), testTrace)
	require.NoError(t, err)
	exp := &memTelemetryExporter{}
	deps := router.Deps{
		Snapshots:         holder,
		TelemetryExporter: exp,
		Recorder:          &recorder{},
	}
	outMiss := rt.Handle(context.Background(), router.Request{Adapter: ad, Parsed: parsedMiss}, deps)
	require.Equal(t, domain.RouteMissBypass, outMiss.State)

	envs := exp.all()
	require.Len(t, envs, 1)
	assert.False(t, envs[0].UpstreamCalled)
	assert.Equal(t, parsedMiss.Raw, envs[0].CallerRequestBody)
	assert.Equal(t, outMiss.Response.Body, envs[0].CallerResponseBody)
	assert.Empty(t, envs[0].UpstreamRequestBody)
	assert.Empty(t, envs[0].UpstreamResponseBody)

	// 2. 命中并调用上游：携带注入后请求体、上游响应体与上游时间窗。
	parsedHit, err := ad.Parse(requestBody("contains badword text", defaultQuestions), testTrace)
	require.NoError(t, err)
	up := &fakeUpstream{
		respond: func(body []byte) upstream.Response {
			r := upstreamEcho(body)
			r.Model = "upstream-m1"
			return r
		},
	}
	prob91 := 0.91
	cust := &fakeCustomizer{
		codes:   []string{"custom_risk"},
		results: []audit.QuestionResult{{Code: "custom_risk", Kind: domain.KindBinary, Probability: &prob91, Triggered: true}},
	}
	nowTick := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	depsHit := router.Deps{
		Snapshots:         holder,
		Upstream:          up,
		Customizer:        cust,
		TelemetryExporter: exp,
		Recorder:          &recorder{},
		Now: func() time.Time {
			nowTick = nowTick.Add(10 * time.Millisecond)
			return nowTick
		},
	}
	outHit := rt.Handle(context.Background(), router.Request{Adapter: ad, Parsed: parsedHit}, depsHit)
	require.Equal(t, domain.RouteHitUpstream, outHit.State)

	envs = exp.all()
	require.Len(t, envs, 2)
	hitEnv := envs[1]
	assert.True(t, hitEnv.UpstreamCalled)
	assert.False(t, hitEnv.UpstreamStart.IsZero())
	assert.False(t, hitEnv.UpstreamEnd.Before(hitEnv.UpstreamStart))
	assert.Equal(t, parsedHit.Raw, hitEnv.CallerRequestBody)
	assert.Equal(t, outHit.Response.Body, hitEnv.CallerResponseBody)
	assert.Contains(t, string(hitEnv.UpstreamRequestBody), "__delens_custom_risk")
	assert.NotEmpty(t, hitEnv.UpstreamResponseBody)
}
