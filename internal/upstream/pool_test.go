package upstream_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/upstream"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func jsonServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		raw, _ := json.Marshal(payload)
		handler(w, r, raw)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPool_ProtocolIsolationPriorityAndWeightedRR(t *testing.T) {
	var hitsA, hitsB, hitsLow, hitsDec atomic.Int32
	srvA := jsonServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	})
	srvB := jsonServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	})
	srvLow := jsonServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		hitsLow.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	})
	srvDec := jsonServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		hitsDec.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":[]}`))
	})

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "primary-a", URL: srvA.URL, APIKey: upstream.NewSecret("k1"), Priority: 100, Weight: 3, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "primary-b", URL: srvB.URL, APIKey: upstream.NewSecret("k2"), Priority: 100, Weight: 1, Enabled: true},
			{ID: 3, Protocol: domain.ProtocolSystemOne, Name: "backup-low", URL: srvLow.URL, APIKey: upstream.NewSecret("k3"), Priority: 10, Weight: 1, Enabled: true},
			{ID: 4, Protocol: domain.ProtocolSystemOne, Name: "disabled-top", URL: srvLow.URL, APIKey: upstream.NewSecret("k4"), Priority: 999, Weight: 1, Enabled: false},
			{ID: 5, Protocol: domain.ProtocolSystemOne, Name: "nokey-top", URL: srvLow.URL, APIKey: upstream.NewSecret(""), Priority: 999, Weight: 1, Enabled: true},
			{ID: 6, Protocol: domain.ProtocolDecisions, Name: "dec-only", URL: srvDec.URL, APIKey: upstream.NewSecret("kd"), Priority: 100, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	// 发送 8 次 System One 请求：仅命中最高优先级（100）健康层，按 3:1 加权轮询（6:2）。
	for i := 0; i < 8; i++ {
		_, err := c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"caller-m"}`), upstream.Meta{})
		require.NoError(t, err)
	}
	assert.Equal(t, int32(6), hitsA.Load())
	assert.Equal(t, int32(2), hitsB.Load())
	assert.Equal(t, int32(0), hitsLow.Load())
	assert.Equal(t, int32(0), hitsDec.Load())

	// Decisions 请求只路由到 decisions 池，互不干扰。
	_, err = c.Do(context.Background(), domain.ProtocolDecisions, []byte(`{"model":"caller-m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), hitsDec.Load())
}

func TestPool_ModelRewritePerAttemptAndAuditEffectiveModel(t *testing.T) {
	var seenModels []string
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&m))
		seenModels = append(seenModels, m["model"].(string))
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&m))
		seenModels = append(seenModels, m["model"].(string))
		assert.Equal(t, "preserved-val", m["state"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m-b","answers":{}}`))
	}))
	defer srv2.Close()

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "a", URL: srv1.URL, APIKey: upstream.NewSecret("k1"), Model: "model-primary", Priority: 10, Weight: 1, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "b", URL: srv2.URL, APIKey: upstream.NewSecret("k2"), Model: "model-backup", Priority: 5, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	origBody := []byte(`{"model":"caller-model","state":"preserved-val"}`)
	resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, origBody, upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, []string{"model-primary", "model-backup"}, seenModels)
	assert.Equal(t, "model-backup", resp.Model)
	assert.Contains(t, string(origBody), `"caller-model"`, "原请求切片不得被就地修改")
}

func TestPool_PassiveBreakerThreshold429RetryAfterAuthAndHalfOpen(t *testing.T) {
	clk := newFakeClock()
	var failPrimary atomic.Bool
	failPrimary.Store(true)
	var statusCode atomic.Int32
	statusCode.Store(http.StatusServiceUnavailable)
	var primaryCalls, backupCalls atomic.Int32

	srvPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		if failPrimary.Load() {
			if statusCode.Load() == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "10")
			}
			w.WriteHeader(int(statusCode.Load()))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srvPrimary.Close()

	srvBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srvBackup.Close()

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "primary", URL: srvPrimary.URL, APIKey: upstream.NewSecret("k1"), Priority: 100, Weight: 1, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "backup", URL: srvBackup.URL, APIKey: upstream.NewSecret("k2"), Priority: 10, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
		Clock:            clk.Now,
	}, nil)
	require.NoError(t, err)

	// 1. 429 立即打开熔断（按 Retry-After=10s 冷却），同一请求即转移至 backup。
	statusCode.Store(http.StatusTooManyRequests)
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), primaryCalls.Load())
	assert.Equal(t, int32(1), backupCalls.Load())

	// 冷却期内直接跳过 primary。
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), primaryCalls.Load())
	assert.Equal(t, int32(2), backupCalls.Load())

	// 2. 冷却 10s 到期进入半开探测，此时 primary 已恢复 → 探测成功并重新关闭熔断。
	clk.Advance(11 * time.Second)
	failPrimary.Store(false)
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(2), primaryCalls.Load())

	// 3. 连续 3 次 5xx 打开默认 30s 熔断；第 1~2 次虽故障转移但未达阈值仍尝试 primary，第 3 次后彻底熔断。
	failPrimary.Store(true)
	statusCode.Store(http.StatusInternalServerError)
	for i := 0; i < 3; i++ {
		_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
		require.NoError(t, err)
	}
	assert.Equal(t, int32(5), primaryCalls.Load())
	// 第 4 次直接走 backup，不再触碰 primary。
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(5), primaryCalls.Load())
	assert.Equal(t, int32(6), backupCalls.Load())

	// 4. 所有端点同时处于打开状态时，返回 KindCircuitOpen 且 Fallback() == true（不发任何网络请求）。
	var srvDeadCalls atomic.Int32
	srvDead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srvDeadCalls.Add(1)
		w.WriteHeader(http.StatusUnauthorized) // 401 立即熔断
	}))
	defer srvDead.Close()

	c2, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 10, Protocol: domain.ProtocolSystemOne, Name: "only", URL: srvDead.URL, APIKey: upstream.NewSecret("k"), Priority: 1, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
		Clock:            clk.Now,
	}, nil)
	require.NoError(t, err)

	_, err = c2.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindAuth, ue.Kind)

	_, err = c2.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindCircuitOpen, ue.Kind)
	assert.True(t, ue.Fallback())
	assert.Equal(t, int32(1), srvDeadCalls.Load(), "熔断打开期不得向端点发出请求")
}

func TestPool_NonRetryable4xxDoesNotFailoverOrTripBreaker(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	srvPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad input"}}`))
	}))
	defer srvPrimary.Close()
	srvBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srvBackup.Close()

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "p", URL: srvPrimary.URL, APIKey: upstream.NewSecret("k1"), Priority: 10, Weight: 1, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "b", URL: srvBackup.URL, APIKey: upstream.NewSecret("k2"), Priority: 5, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	for i := 0; i < 5; i++ {
		resp, err := c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
		var ue *upstream.Error
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, upstream.KindStatus4xx, ue.Kind)
		assert.Equal(t, 400, resp.StatusCode)
	}
	assert.Equal(t, int32(5), primaryCalls.Load(), "400 不触发熔断")
	assert.Equal(t, int32(0), backupCalls.Load(), "400 不故障转移")
}

func TestPool_HalfOpenSingleProbeGuard(t *testing.T) {
	clk := newFakeClock()
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	var primaryCalls, backupCalls atomic.Int32
	var primaryFail atomic.Bool
	primaryFail.Store(true)

	srvPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := primaryCalls.Add(1)
		if primaryFail.Load() {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if n == 2 {
			close(probeStarted)
			<-releaseProbe
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srvPrimary.Close()
	srvBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srvBackup.Close()

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "p", URL: srvPrimary.URL, APIKey: upstream.NewSecret("k1"), Priority: 10, Weight: 1, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "b", URL: srvBackup.URL, APIKey: upstream.NewSecret("k2"), Priority: 5, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
		Clock:            clk.Now,
	}, nil)
	require.NoError(t, err)

	// 429 触发 5s 熔断。
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)

	clk.Advance(6 * time.Second)
	primaryFail.Store(false)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
		assert.NoError(t, err)
	}()

	<-probeStarted
	// 半开探测进行中，另一请求应走 backup 而非打向正在探测的 primary。
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(2), backupCalls.Load())
	assert.Equal(t, int32(2), primaryCalls.Load())

	close(releaseProbe)
	wg.Wait()
}

func TestPool_CanceledDoesNotTripBreakerOrFailover(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	srvPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srvPrimary.Close()
	defer close(release)
	srvBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m"}`))
	}))
	defer srvBackup.Close()

	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "p", URL: srvPrimary.URL, APIKey: upstream.NewSecret("k1"), Priority: 10, Weight: 1, Enabled: true},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "b", URL: srvBackup.URL, APIKey: upstream.NewSecret("k2"), Priority: 5, Weight: 1, Enabled: true},
		},
		Timeout:          time.Second,
		MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	_, err = c.Do(ctx, domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindCanceled, ue.Kind)
	assert.False(t, ue.Fallback())
	assert.Equal(t, int32(0), backupCalls.Load(), "客户端取消不得故障转移")

	statuses := c.PoolStatus()
	require.Len(t, statuses, 2)
	assert.Equal(t, upstream.BreakerClosed, statuses[0].State)
	assert.Equal(t, 0, statuses[0].ConsecutiveFailures, "客户端取消不计入熔断连续失败")
}

func TestPool_RetryAfterClampOverflowNegativeAndHTTPDate(t *testing.T) {
	baseClk := newFakeClock()
	base := baseClk.Now()
	cases := []struct {
		name        string
		retryAfter  string
		wantCoolMin time.Duration
		wantCoolMax time.Duration
	}{
		{name: "正数秒裁剪下限0->1s", retryAfter: "0", wantCoolMin: time.Second, wantCoolMax: time.Second},
		{name: "正数秒超上限->5m", retryAfter: "999", wantCoolMin: 5 * time.Minute, wantCoolMax: 5 * time.Minute},
		{name: "超大整数溢出防护->5m", retryAfter: "10000000000", wantCoolMin: 5 * time.Minute, wantCoolMax: 5 * time.Minute},
		{name: "负数回退默认15s", retryAfter: "-5", wantCoolMin: 15 * time.Second, wantCoolMax: 15 * time.Second},
		{name: "非法文本回退默认15s", retryAfter: "not-a-date", wantCoolMin: 15 * time.Second, wantCoolMax: 15 * time.Second},
		{name: "HTTPDate格式120s", retryAfter: base.Add(120 * time.Second).Format(http.TimeFormat), wantCoolMin: 119 * time.Second, wantCoolMax: 121 * time.Second},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk := newFakeClock()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()

			c, err := upstream.New(upstream.Config{
				Accounts: []upstream.Account{
					{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "p", URL: srv.URL, APIKey: upstream.NewSecret("k1"), Priority: 10, Weight: 1, Enabled: true},
				},
				Timeout:          time.Second,
				MaxResponseBytes: 4096,
				Clock:            clk.Now,
			}, nil)
			require.NoError(t, err)

			_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
			require.Error(t, err)

			st := c.PoolStatus()[0]
			assert.Equal(t, upstream.BreakerOpen, st.State)
			require.NotNil(t, st.OpenUntil)
			d := st.OpenUntil.Sub(clk.Now())
			assert.GreaterOrEqual(t, d, tc.wantCoolMin)
			assert.LessOrEqual(t, d, tc.wantCoolMax)
		})
	}
}

func TestPool_AuthCooldown60sAndMaxAttemptsCap4AndAllDisabledNotConfigured(t *testing.T) {
	clk := newFakeClock()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	// 5 个可用账号全失败：单请求最多尝试 4 次。
	accs := make([]upstream.Account, 5)
	for i := range accs {
		accs[i] = upstream.Account{
			ID: int64(i + 1), Protocol: domain.ProtocolSystemOne, Name: fmt.Sprintf("a-%d", i+1),
			URL: srv.URL, APIKey: upstream.NewSecret("k"), Priority: 5 - i, Weight: 1, Enabled: true,
		}
	}
	c, err := upstream.New(upstream.Config{Accounts: accs, Timeout: time.Second, MaxResponseBytes: 4096, Clock: clk.Now}, nil)
	require.NoError(t, err)
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.Error(t, err)
	assert.Equal(t, int32(4), hits.Load(), "单请求故障转移上限应为 4 次")

	// 401/403 立即打开熔断 60s。
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv403.Close()
	cAuth, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 10, Protocol: domain.ProtocolSystemOne, Name: "auth", URL: srv403.URL, APIKey: upstream.NewSecret("k"), Enabled: true, Weight: 1},
		},
		Timeout: time.Second, MaxResponseBytes: 4096, Clock: clk.Now,
	}, nil)
	require.NoError(t, err)
	_, _ = cAuth.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	st := cAuth.PoolStatus()[0]
	assert.Equal(t, upstream.BreakerOpen, st.State)
	require.NotNil(t, st.OpenUntil)
	assert.Equal(t, 60*time.Second, st.OpenUntil.Sub(clk.Now()))

	// 停用或无凭证账号均不进入活跃池 -> KindNotConfigured。
	cNone, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "off", URL: srv.URL, APIKey: upstream.NewSecret("k"), Enabled: false, Weight: 1},
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "nokey", URL: srv.URL, Enabled: true, Weight: 1},
		},
		Timeout: time.Second, MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)
	_, err = cNone.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindNotConfigured, ue.Kind)
}

func TestPool_PerAccountTimeoutAndNonJSONPassthroughModel(t *testing.T) {
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srvSlow.Close()
	srvFast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srvFast.Close()

	// 账号级 Timeout 30ms 覆盖全局 2s。
	c, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 1, Protocol: domain.ProtocolSystemOne, Name: "s", URL: srvSlow.URL, APIKey: upstream.NewSecret("k"), Enabled: true, Weight: 1, Timeout: 30 * time.Millisecond},
		},
		Timeout: 2 * time.Second, MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)
	_, err = c.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindTimeout, ue.Kind)

	// 非 JSON 对象透传时不得错误上报 Model 改写。
	cNonJSON, err := upstream.New(upstream.Config{
		Accounts: []upstream.Account{
			{ID: 2, Protocol: domain.ProtocolSystemOne, Name: "f", URL: srvFast.URL, APIKey: upstream.NewSecret("k"), Model: "rewritten-m", Enabled: true, Weight: 1},
		},
		Timeout: 2 * time.Second, MaxResponseBytes: 4096,
	}, nil)
	require.NoError(t, err)
	resp, err := cNonJSON.Do(context.Background(), domain.ProtocolSystemOne, []byte(`not-json`), upstream.Meta{})
	require.NoError(t, err)
	assert.Empty(t, resp.Model, "非 JSON 对象未发生模型改写时 resp.Model 应保持空")
}
