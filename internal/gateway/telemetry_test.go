package gateway_test

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/telemetry"
	"github.com/EquentR/delens/internal/upstream"
)

func TestGateway_端到端外发与命中过滤及热更新(t *testing.T) {
	var mu sync.Mutex
	var payloads []string

	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reader io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, err := gzip.NewReader(r.Body)
			require.NoError(t, err)
			defer gz.Close()
			reader = gz
		}
		b, err := io.ReadAll(reader)
		require.NoError(t, err)
		mu.Lock()
		payloads = append(payloads, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	upSrv := httptest.NewServer(&fakeUpstreamHandler{
		respond: func(body []byte) (int, string) {
			return http.StatusOK, decUpstreamResponse(0.05, 0.95)
		},
	})
	defer upSrv.Close()

	reg := newTestRegistry()
	holder := newTestSnapshot(t)

	upClient, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolDecisions: {URL: upSrv.URL, APIKey: upstream.NewSecret("up-secret")},
		},
		Timeout:          2 * time.Second,
		MaxResponseBytes: 4 << 20,
	}, nil)
	require.NoError(t, err)

	exp := telemetry.NewDynamicExporter(telemetry.ExporterOptions{
		QueueCap:       32,
		BatchSize:      1,
		FlushInterval:  10 * time.Millisecond,
		RequestTimeout: 2 * time.Second,
		Logger:         zap.NewNop(),
	})
	defer func() { _ = exp.Close(context.Background()) }()

	// 初始：hit_only + OTLP/JSON。
	exp.Update(telemetry.Config{
		Mode:            telemetry.ModeOTLP,
		ExportScope:     telemetry.ScopeHitOnly,
		IncludePayloads: true,
		MaxPayloadBytes: telemetry.DefaultMaxPayloadBytes,
		OTLPEndpoint:    collector.URL,
		OTLPSignal:      telemetry.SignalTraces,
		OTLPEncoding:    telemetry.EncodingJSON,
	})

	gw, err := gateway.New(gateway.Deps{
		Registry:          reg,
		Snapshots:         holder,
		Upstream:          upClient,
		Recorder:          &memRecorder{},
		TelemetryExporter: exp,
		Logger:            zap.NewNop(),
	})
	require.NoError(t, err)

	// 请求 1：未命中（MISS_BYPASS）—— hit_only 下不应外发。
	reqMiss := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(string(decCleanBody())))
	reqMiss.Header.Set("Content-Type", "application/json")
	recMiss := httptest.NewRecorder()
	gw.ServeHTTP(recMiss, reqMiss)
	require.Equal(t, http.StatusOK, recMiss.Code)

	// 请求 2：命中（HIT_UPSTREAM + 注入分类 fraud）—— 应外发双 Span 并包含原请求与注入请求/上游返回，不泄露调用方 Authorization。
	reqHit := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(string(decHitBody())))
	reqHit.Header.Set("Content-Type", "application/json")
	reqHit.Header.Set("Authorization", "Bearer dlns-caller-secret-should-not-leak")
	recHit := httptest.NewRecorder()
	gw.ServeHTTP(recHit, reqHit)
	require.Equal(t, http.StatusOK, recHit.Code)

	require.Eventually(t, func() bool {
		return exp.Stats().ExportedTotal == 1
	}, 2*time.Second, 20*time.Millisecond)

	mu.Lock()
	require.Len(t, payloads, 1)
	hitBody := payloads[0]
	mu.Unlock()
	assert.Contains(t, hitBody, "check: badword content")
	assert.Contains(t, hitBody, "__delens_fraud")
	assert.Contains(t, hitBody, "delens.upstream.decision")
	assert.NotContains(t, hitBody, "dlns-caller-secret-should-not-leak")

	// 热更新为 all + Langfuse。
	exp.Update(telemetry.Config{
		Mode:              telemetry.ModeLangfuse,
		ExportScope:       telemetry.ScopeAll,
		IncludePayloads:   true,
		MaxPayloadBytes:   telemetry.DefaultMaxPayloadBytes,
		LangfuseBaseURL:   collector.URL,
		LangfusePublicKey: "pk",
		LangfuseSecretKey: "sk",
	})

	reqMiss2 := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(string(decCleanBody())))
	reqMiss2.Header.Set("Content-Type", "application/json")
	recMiss2 := httptest.NewRecorder()
	gw.ServeHTTP(recMiss2, reqMiss2)
	require.Equal(t, http.StatusOK, recMiss2.Code)

	require.Eventually(t, func() bool {
		return exp.Stats().ExportedTotal == 2
	}, 2*time.Second, 20*time.Millisecond)

	mu.Lock()
	require.Len(t, payloads, 2)
	missBody := payloads[1]
	mu.Unlock()
	assert.Contains(t, missBody, "no problem here")
	assert.NotContains(t, missBody, "delens.upstream.decision")
}
