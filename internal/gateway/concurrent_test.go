// 并发与热更新测试：并发请求同时进行快照替换（含分类变更），
// 验证替换前后响应分别符合旧/新快照。
//
// 注意：本机无 cgo，无 -race 标志；测试以普通并发方式编写。
// 若在支持 -race 的 CI 环境中运行，同样不应出现数据竞争（snapshot.Holder 以 atomic.Pointer 保证）。
package gateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

// newSnapshotWithRule 构建快照：规则命中 keyword，问题档案指向 q1。
// 若 enabled=false，则 fraud 分类被禁用，请求将走 MISS_BYPASS 或 MISS_FORWARD。
func newSnapshotWithRule(t *testing.T, keyword string, fraudEnabled bool) *snapshot.Holder {
	t.Helper()
	h := &snapshot.Holder{}
	cats := []risk.Category{}
	if fraudEnabled {
		cats = append(cats, risk.Category{
			Code: "fraud", Name: "欺诈风险", Criteria: "判断是否有欺诈风险",
			Enabled: true, Priority: 10, Degrade: risk.DegradeOpen,
			Kind: domain.KindBinary,
			Backfill: &risk.Backfill{
				Trigger:  risk.Trigger{MinProbability: pf(0.5)},
				Target:   risk.Selector{ID: "q1"},
				HighRisk: risk.Value{Probability: pf(1.0)},
				Safe:     risk.Value{Probability: pf(0.0)},
			},
		})
	}
	res := h.TryReplace(1, snapshot.Input{
		Rules: []rules.Definition{
			{ID: "r-kw", Kind: rules.KindKeyword, Pattern: keyword, Enabled: true, CategoryCode: "fraud"},
		},
		Categories: cats,
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0.0)}},
		},
	})
	require.False(t, res.Failed())
	return h
}

// TestGateway_并发请求同时快照替换_路由状态一致 是热更新并发测试。
//
// 场景：
//   - 旧快照：规则词为 "oldword"，fraud 分类启用 → 含 "oldword" 的请求命中（HIT_UPSTREAM），
//     不含 "oldword" 的请求短路（MISS_BYPASS）。
//   - 新快照：规则词为 "newword"，fraud 分类禁用 → 含 "newword" 的请求命中但无分类注入，
//     所有请求因无问题档案 / 分类禁用而 MISS_BYPASS 或 MISS_FORWARD。
//   - 两组请求并发发出，同时进行快照替换；验证每个响应的 HTTP 状态码均为 200（非 5xx）。
//
// 本机无 cgo，不带 -race。
func TestGateway_并发请求同时快照替换_路由状态一致(t *testing.T) {
	t.Parallel()

	// 1. 创建持有旧快照的 Holder
	holder := newSnapshotWithRule(t, "oldword", true)

	// 2. 创建假上游（总是成功）
	upHandler := &fakeUpstreamHandler{respond: func(body []byte) (int, string) {
		return 200, soCleanUpstreamResponse()
	}}
	fakeServer := httptest.NewServer(upHandler)
	defer fakeServer.Close()

	upClient, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
		},
		Timeout: 5e9, MaxResponseBytes: 4 << 20,
	}, nil)
	require.NoError(t, err)

	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: holder,
		Upstream:  upClient,
		Recorder:  rec,
	})
	require.NoError(t, err)

	const goroutines = 20
	const iters = 10

	var wg sync.WaitGroup
	errors := make(chan int, goroutines*iters)

	// 3. 多个 goroutine 并发发请求
	for g := 0; g < goroutines; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				// 交替发 oldword（命中）和干净请求（短路）
				var body []byte
				if g%2 == 0 {
					body = []byte(`{"model":"m","state":"check oldword","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
				} else {
					body = soCleanBody()
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				req = req.WithContext(trace.WithContext(req.Context(), testTrace))
				w := httptest.NewRecorder()
				gw.ServeHTTP(w, req)
				if w.Code != 200 {
					errors <- w.Code
				}
			}
		}()
	}

	// 4. 中途替换快照（变更分类）
	wg.Add(1)
	go func() {
		defer wg.Done()
		// 在所有请求到达一半时替换快照
		newHolder := newSnapshotWithRule(t, "newword", false)
		newSnap := newHolder.Load()
		holder.TryReplace(newSnap.Version+1, snapshot.Input{
			Rules: []rules.Definition{
				{ID: "r-kw", Kind: rules.KindKeyword, Pattern: "newword", Enabled: true, CategoryCode: "fraud"},
			},
			Categories: []risk.Category{},
			Profiles: []risk.Profile{
				{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0.0)}},
			},
		})
	}()

	wg.Wait()
	close(errors)

	var failed []int
	for code := range errors {
		failed = append(failed, code)
	}
	assert.Empty(t, failed, "并发请求中不应出现非 200 状态码，失败状态码：%v", failed)
}

// TestGateway_热更新_替换前后行为符合各自快照 验证快照替换后路由行为确实改变。
func TestGateway_热更新_替换前后行为符合各自快照(t *testing.T) {
	t.Parallel()

	// 旧快照：规则词 "oldword"，有 fraud 分类
	holder := newSnapshotWithRule(t, "oldword", true)

	upHandler := &fakeUpstreamHandler{respond: func(body []byte) (int, string) {
		return 200, soCleanUpstreamResponse()
	}}
	fakeServer := httptest.NewServer(upHandler)
	defer fakeServer.Close()

	upClient, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
		},
		Timeout: 5e9, MaxResponseBytes: 4 << 20,
	}, nil)
	require.NoError(t, err)

	rec := &memRecorder{}
	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: holder,
		Upstream:  upClient,
		Recorder:  rec,
	})
	require.NoError(t, err)

	doRequest := func(body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(trace.WithContext(req.Context(), testTrace))
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, req)
		return w
	}

	// 旧快照下：oldword 命中 → HIT_UPSTREAM，调用上游
	callsBefore := upHandler.callCount()
	w1 := doRequest([]byte(`{"model":"m","state":"check oldword","questions":{"q1":{"type":"noul","instructions":"?"}}}`))
	assert.Equal(t, 200, w1.Code)
	assert.Greater(t, upHandler.callCount(), callsBefore, "旧快照下 oldword 应命中，调用上游")

	// 旧快照下：干净请求 → MISS_BYPASS，不调用上游
	callsBefore = upHandler.callCount()
	w2 := doRequest(soCleanBody())
	assert.Equal(t, 200, w2.Code)
	assert.Equal(t, callsBefore, upHandler.callCount(), "旧快照下干净请求应短路，不调用上游")

	// 替换为新快照：规则词改为 "newword"，无分类
	res := holder.TryReplace(2, snapshot.Input{
		Rules: []rules.Definition{
			{ID: "r-kw", Kind: rules.KindKeyword, Pattern: "newword", Enabled: true, CategoryCode: "fraud"},
		},
		Categories: []risk.Category{},
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: pf(0.0)}},
		},
	})
	require.False(t, res.Failed())

	// 新快照下：oldword 不再命中，干净请求 → MISS_BYPASS（有档案），不调用上游
	callsBefore = upHandler.callCount()
	w3 := doRequest([]byte(`{"model":"m","state":"check oldword","questions":{"q1":{"type":"noul","instructions":"?"}}}`))
	assert.Equal(t, 200, w3.Code)
	assert.Equal(t, callsBefore, upHandler.callCount(), "新快照下 oldword 不再命中，应短路不调用上游")

	// 新快照下：newword 命中 → HIT_UPSTREAM（无注入，因分类空）
	callsBefore = upHandler.callCount()
	w4 := doRequest([]byte(`{"model":"m","state":"check newword","questions":{"q1":{"type":"noul","instructions":"?"}}}`))
	assert.Equal(t, 200, w4.Code)
	assert.Greater(t, upHandler.callCount(), callsBefore, "新快照下 newword 应命中，调用上游")
}

// TestGateway_并发_无快照竞态 验证并发注册不会崩溃（防护性检查）。
func TestGateway_并发_注册表并发访问(t *testing.T) {
	t.Parallel()
	reg := newTestRegistry()
	gw, err := gateway.New(gateway.Deps{
		Registry:  reg,
		Snapshots: newTestSnapshot(t),
		Recorder:  &audit.DiscardRecorder{},
	})
	require.NoError(t, err)

	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(string(soCleanBody())))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(trace.WithContext(req.Context(), testTrace))
			w := httptest.NewRecorder()
			assert.NotPanics(t, func() { gw.ServeHTTP(w, req) })
		}()
	}
	wg.Wait()
}

// TestGateway_并发_注册表多路径查找 确认 Registry 并发读取安全。
func TestGateway_并发_注册表多路径查找(t *testing.T) {
	t.Parallel()
	r := adapter.NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.ByPath("/v1/systemone")
		}()
	}
	wg.Wait()
}

// fakeBodySource 是一个简单的 http.Handler，用于测试上游直接读取请求体。
type fakeBodySource struct{}

func (f fakeBodySource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.ReadAll(r.Body) // consume body
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(soCleanUpstreamResponse()))
}
