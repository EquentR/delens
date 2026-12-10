package telemetry_test

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/telemetry"
)

func readMaybeGzip(t *testing.T, r *http.Request) []byte {
	t.Helper()
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		require.NoError(t, err)
		defer gz.Close()
		reader = gz
	}
	b, err := io.ReadAll(reader)
	require.NoError(t, err)
	return b
}

func TestDynamicExporter_OTLP外发重试与命中过滤(t *testing.T) {
	var mu sync.Mutex
	var traceReqs [][]byte
	var authHeaders []string
	var failFirst atomic.Bool
	failFirst.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readMaybeGzip(t, r)
		if r.URL.Path != "/v1/traces" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if failFirst.Swap(false) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		traceReqs = append(traceReqs, body)
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	exp := telemetry.NewDynamicExporter(telemetry.ExporterOptions{
		QueueCap:       32,
		BatchSize:      10,
		FlushInterval:  20 * time.Millisecond,
		RequestTimeout: time.Second,
		RetryBackoff:   10 * time.Millisecond,
		MaxRetries:     2,
		Logger:         zap.NewNop(),
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, exp.Close(ctx))
	}()

	exp.Update(telemetry.Config{
		Mode:            telemetry.ModeOTLP,
		ExportScope:     telemetry.ScopeHitOnly,
		IncludePayloads: true,
		MaxPayloadBytes: telemetry.DefaultMaxPayloadBytes,
		OTLPEndpoint:    srv.URL,
		OTLPSignal:      telemetry.SignalTraces,
		OTLPEncoding:    telemetry.EncodingJSON,
		OTLPHeaders:     map[string]string{"Authorization": "Bearer secret-tok"},
	})

	// 非命中事件应被 hit_only 过滤，不进入队列。
	exp.Emit(telemetry.Envelope{
		Event: audit.Event{
			TraceID:       "short-miss",
			Protocol:      domain.ProtocolSystemOne,
			RouteState:    domain.RouteMissBypass,
			RetentionTier: audit.TierShort,
		},
		CallStart: time.Now().Add(-5 * time.Millisecond),
		CallEnd:   time.Now(),
	})

	// 命中事件应被外发并在首次 503 后自动重试成功。
	exp.Emit(sampleItem(true, true).Envelope)

	require.Eventually(t, func() bool {
		return exp.Stats().ExportedTotal == 1
	}, 2*time.Second, 20*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, traceReqs, 1)
	assert.Equal(t, []string{"Bearer secret-tok"}, authHeaders)
	assert.Contains(t, string(traceReqs[0]), "4bf92f3577b34da6a3ce929d0e0e4736")
	assert.NotContains(t, string(traceReqs[0]), "short-miss")
}

func TestDynamicExporter_LangfuseTraces与Scores联动(t *testing.T) {
	var mu sync.Mutex
	var gotTraceAuth string
	var gotVersion string
	var gotScores []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readMaybeGzip(t, r)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/public/otel/v1/traces":
			gotTraceAuth = r.Header.Get("Authorization")
			gotVersion = r.Header.Get("x-langfuse-ingestion-version")
			w.WriteHeader(http.StatusOK)
		case "/api/public/scores":
			var m map[string]any
			require.NoError(t, json.Unmarshal(body, &m))
			gotScores = append(gotScores, m)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	exp := telemetry.NewDynamicExporter(telemetry.ExporterOptions{
		QueueCap:       32,
		BatchSize:      10,
		FlushInterval:  20 * time.Millisecond,
		RequestTimeout: time.Second,
		MaxRetries:     1,
		Logger:         zap.NewNop(),
	})
	defer func() { _ = exp.Close(context.Background()) }()

	exp.Update(telemetry.Config{
		Mode:                 telemetry.ModeLangfuse,
		ExportScope:          telemetry.ScopeAll,
		IncludePayloads:      true,
		MaxPayloadBytes:      telemetry.DefaultMaxPayloadBytes,
		LangfuseBaseURL:      srv.URL,
		LangfusePublicKey:    "pk-1",
		LangfuseSecretKey:    "sk-1",
		LangfuseExportScores: true,
	})

	exp.Emit(sampleItem(true, true).Envelope)

	require.Eventually(t, func() bool {
		st := exp.Stats()
		return st.ExportedTotal == 1 && st.ScoreExportedTotal == 6
	}, 2*time.Second, 20*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("pk-1:sk-1"))
	assert.Equal(t, wantAuth, gotTraceAuth)
	assert.Equal(t, "4", gotVersion)
	assert.Len(t, gotScores, 6)
}

func TestDynamicExporter_慢接收端不阻塞Emit且满队丢弃计数(t *testing.T) {
	block := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer close(block)

	exp := telemetry.NewDynamicExporter(telemetry.ExporterOptions{
		QueueCap:       2,
		BatchSize:      1,
		FlushInterval:  10 * time.Millisecond,
		RequestTimeout: 500 * time.Millisecond,
		MaxRetries:     0,
		Logger:         zap.NewNop(),
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_ = exp.Close(ctx)
	}()

	exp.Update(telemetry.Config{
		Mode:         telemetry.ModeOTLP,
		ExportScope:  telemetry.ScopeAll,
		OTLPEndpoint: srv.URL,
		OTLPSignal:   telemetry.SignalLogs,
		OTLPEncoding: telemetry.EncodingProtobuf,
	})

	start := time.Now()
	for i := 0; i < 20; i++ {
		exp.Emit(sampleItem(false, false).Envelope)
	}
	assert.Less(t, time.Since(start), 50*time.Millisecond, "Emit 绝不可阻塞")
	assert.Greater(t, exp.Stats().ExportDroppedTotal, int64(0))
}

func TestTestConnection_同步校验草稿配置(t *testing.T) {
	var hitTrace, hitScore atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/otel/v1/traces":
			hitTrace.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/api/public/scores":
			hitScore.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	res := telemetry.TestConnection(context.Background(), telemetry.Config{
		Mode:                 telemetry.ModeLangfuse,
		ExportScope:          telemetry.ScopeHitOnly,
		LangfuseBaseURL:      srv.URL,
		LangfusePublicKey:    "pk",
		LangfuseSecretKey:    "sk",
		LangfuseExportScores: true,
	}, 2*time.Second)
	assert.True(t, res.OK)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, int32(1), hitTrace.Load())
	assert.Equal(t, int32(1), hitScore.Load())
}

func TestDynamicExporter_401不重试并记录错误类型(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	exp := telemetry.NewDynamicExporter(telemetry.ExporterOptions{
		QueueCap:       8,
		BatchSize:      1,
		FlushInterval:  10 * time.Millisecond,
		RequestTimeout: time.Second,
		RetryBackoff:   10 * time.Millisecond,
		MaxRetries:     3,
		Logger:         zap.NewNop(),
	})
	defer func() { _ = exp.Close(context.Background()) }()

	exp.Update(telemetry.Config{
		Mode:         telemetry.ModeOTLP,
		ExportScope:  telemetry.ScopeAll,
		OTLPEndpoint: srv.URL,
		OTLPSignal:   telemetry.SignalTraces,
		OTLPEncoding: telemetry.EncodingProtobuf,
	})
	exp.Emit(sampleItem(false, false).Envelope)

	require.Eventually(t, func() bool {
		return exp.Stats().ExportFailedTotal == 1
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, int32(1), hits.Load(), "401 不应触发重试")
	assert.Equal(t, "auth_rejected", exp.Stats().LastErrorType)
}
