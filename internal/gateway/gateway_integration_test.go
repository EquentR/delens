//go:build integration

// 集成测试：PG + 假上游 + 真实 store/reload 链路，验证从 config import 到网关行为改变的完整路径。
package gateway_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/gateway"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
	"github.com/EquentR/delens/internal/trace"
	"github.com/EquentR/delens/internal/upstream"
)

// storeSource 把 store.ConfigStore 适配为 reload.Source（与 cmd/server 中相同的适配器，
// 集成测试中不能 import cmd/server，故在此处复制）。
type storeSource struct{ cs *store.ConfigStore }

func (s storeSource) Load(ctx context.Context) (reload.Loaded, error) {
	st, err := s.cs.Load(ctx)
	if err != nil {
		return reload.Loaded{}, err
	}
	return reload.Loaded{
		Version:  st.Version,
		Input:    snapshot.Input{Rules: st.Config.Rules, Categories: st.Config.Categories, Profiles: st.Config.Profiles},
		Warnings: st.Warnings,
	}, nil
}

// TestGatewayIntegration_完整链路_configImport到网关行为 验证从 store 写入规则到网关响应改变的完整链路：
//  1. 创建临时 PG 数据库并迁移；
//  2. 写入规则（keyword = "badword"）、分类与档案；
//  3. 启动 reload.Listener，等待快照就绪；
//  4. 创建网关 + 假上游 + 真实 HTTP 监听器；
//  5. 断言：含 "badword" 的请求命中（上游被调用）；
//  6. 更新规则（新关键词 = "newbad"），等待快照热更新；
//  7. 断言：旧关键词不再命中，新关键词命中。
func TestGatewayIntegration_完整链路_configImport到网关行为(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// 1. 创建临时数据库并迁移
	st := storetest.NewMigratedStore(t)
	cs := store.NewConfigStore(st)

	// 2. 写入初始规则与档案
	fp := pf(0.0)
	minP := pf(0.5)
	initCfg := store.ConfigSet{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true, CategoryCode: "fraud"},
		},
		Categories: []risk.Category{
			{
				Code: "fraud", Name: "欺诈风险", Criteria: "判断是否有欺诈风险",
				Enabled: true, Priority: 10, Degrade: risk.DegradeOpen,
				Kind: domain.KindBinary,
				Backfill: &risk.Backfill{
					Trigger:  risk.Trigger{MinProbability: minP},
					Target:   risk.Selector{ID: "q1"},
					HighRisk: risk.Value{Probability: pf(1.0)},
					Safe:     risk.Value{Probability: fp},
				},
			},
		},
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp}},
		},
	}
	_, err := cs.Apply(ctx, initCfg, store.ApplyOptions{})
	require.NoError(t, err, "写入初始配置失败")

	// 3. 启动 reload.Listener
	holder := &snapshot.Holder{}
	rl, err := reload.New(reload.Options{
		Source: storeSource{cs},
		Holder: holder,
		Dial: func(ctx context.Context) (reload.Conn, error) {
			c, err := st.DialNotify(ctx, store.RulesChannel)
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		ReconcileInterval: 500 * time.Millisecond,
	})
	require.NoError(t, err)
	reloadCtx, stopReload := context.WithCancel(ctx)
	reloadDone := make(chan struct{})
	go func() {
		defer close(reloadDone)
		_ = rl.Run(reloadCtx)
	}()
	t.Cleanup(func() { stopReload(); <-reloadDone })

	// 等待首个快照就绪
	for i := 0; i < 20; i++ {
		if holder.Load() != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.NotNil(t, holder.Load(), "首个快照应在合理时间内就绪")

	// 4. 创建假上游
	upHandler := &fakeUpstreamHandler{respond: func([]byte) (int, string) {
		return 200, soCleanUpstreamResponse()
	}}
	fakeServer := httptest.NewServer(upHandler)
	defer fakeServer.Close()

	upClient, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: fakeServer.URL, APIKey: upstream.NewSecret("test-key")},
		},
		Timeout: 10 * time.Second, MaxResponseBytes: 4 << 20,
	}, nil)
	require.NoError(t, err)

	// 5. 创建网关
	rec := &memRecorder{}
	gw, gwErr := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: holder,
		Upstream:  upClient,
		Recorder:  rec,
	})
	require.NoError(t, gwErr)

	// 6. 启动真实 HTTP 监听器
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{Handler: gw}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	addr := ln.Addr().String()
	client := &http.Client{Timeout: 10 * time.Second}

	doPost := func(body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			"http://"+addr+"/v1/systemone", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(trace.HeaderName, testTrace)
		resp, err := client.Do(req)
		require.NoError(t, err)
		return resp
	}

	// 7. 断言：含 "badword" 的请求命中（上游被调用）
	callsBefore := upHandler.callCount()
	resp1 := doPost(`{"model":"m","state":"check: badword","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
	_ = resp1.Body.Close()
	assert.Equal(t, http.StatusOK, resp1.StatusCode, "命中请求应返回 200")
	assert.Greater(t, upHandler.callCount(), callsBefore, "命中请求应调用上游")

	// 8. 干净请求 → MISS_BYPASS（不调用上游）
	callsBefore = upHandler.callCount()
	resp2 := doPost(`{"model":"m","state":"no problem","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
	_ = resp2.Body.Close()
	assert.Equal(t, http.StatusOK, resp2.StatusCode)
	assert.Equal(t, callsBefore, upHandler.callCount(), "干净请求应短路，不调用上游")

	// 9. 更新规则（旧词 badword → 新词 newbad）
	updCfg := store.ConfigSet{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "newbad", Enabled: true, CategoryCode: "fraud"},
		},
		Categories: initCfg.Categories,
		Profiles:   initCfg.Profiles,
	}
	_, err = cs.Apply(ctx, updCfg, store.ApplyOptions{PruneRules: true, PruneCategories: true, PruneProfiles: true})
	require.NoError(t, err, "更新配置失败")

	// 等待热更新（最多 3s）
	for i := 0; i < 30; i++ {
		s := holder.Load()
		if s != nil && s.Version > 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 10. 新快照下：旧词不再命中（短路），新词命中
	callsBefore = upHandler.callCount()
	resp3 := doPost(`{"model":"m","state":"check: badword","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
	_ = resp3.Body.Close()
	assert.Equal(t, http.StatusOK, resp3.StatusCode)
	assert.Equal(t, callsBefore, upHandler.callCount(), "热更新后 badword 不应再命中，应短路")

	callsBefore = upHandler.callCount()
	resp4 := doPost(`{"model":"m","state":"check: newbad","questions":{"q1":{"type":"noul","instructions":"?"}}}`)
	_ = resp4.Body.Close()
	assert.Equal(t, http.StatusOK, resp4.StatusCode)
	assert.Greater(t, upHandler.callCount(), callsBefore, "热更新后 newbad 应命中，调用上游")
}

// TestGatewayIntegration_哨兵_审计表所有列不含哨兵 (G4 集成断言)。
// 验证哨兵字符串不出现在 PG audit_events 表的任何列（route_state、route_reason、
// trace_id、upstream_model、category_codes、matched_rule_ids 等）。
func TestGatewayIntegration_哨兵_审计表所有列不含哨兵(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	st := storetest.NewMigratedStore(t)
	cs := store.NewConfigStore(st)

	fp := pf(0.0)
	minP := pf(0.5)
	_, err := cs.Apply(ctx, store.ConfigSet{
		Rules: []rules.Definition{
			{ID: "r-bad", Kind: rules.KindKeyword, Pattern: "badword", Enabled: true, CategoryCode: "fraud"},
		},
		Categories: []risk.Category{
			{
				Code: "fraud", Name: "欺诈风险", Criteria: "判断",
				Enabled: true, Priority: 10, Degrade: risk.DegradeOpen,
				Kind: domain.KindBinary,
				Backfill: &risk.Backfill{
					Trigger:  risk.Trigger{MinProbability: minP},
					Target:   risk.Selector{ID: "q1"},
					HighRisk: risk.Value{Probability: pf(1.0)},
					Safe:     risk.Value{Probability: fp},
				},
			},
		},
		Profiles: []risk.Profile{
			{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: fp}},
		},
	}, store.ApplyOptions{})

	holder := &snapshot.Holder{}
	rl, err := reload.New(reload.Options{
		Source: storeSource{store.NewConfigStore(st)},
		Holder: holder,
		Dial: func(ctx context.Context) (reload.Conn, error) {
			c, err := st.DialNotify(ctx, store.RulesChannel)
			return c, err
		},
		ReconcileInterval: 500 * time.Millisecond,
	})
	require.NoError(t, err)
	reloadCtx, stopReload := context.WithCancel(ctx)
	go func() { _ = rl.Run(reloadCtx) }()
	t.Cleanup(stopReload)

	for i := 0; i < 20; i++ {
		if holder.Load() != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.NotNil(t, holder.Load())

	// 假上游返回含哨兵的响应
	fakeUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"` + sentinel + `-m","answers":{"q1":{"type":"noul","noul":0.1}},"usage":{"input_tokens":0,"output_tokens":0}}`))
	}))
	defer fakeUp.Close()

	upClient, err := upstream.New(upstream.Config{
		Endpoints: map[domain.Protocol]upstream.Endpoint{
			domain.ProtocolSystemOne: {URL: fakeUp.URL, APIKey: upstream.NewSecret("key")},
		},
		Timeout: 5 * time.Second, MaxResponseBytes: 4 << 20,
	}, nil)
	require.NoError(t, err)

	// 使用 GORM Sink 写入审计表
	require.NoError(t, err)

	gormSink := audit.NewGormSink(st.DB)
	auditWriter := audit.NewWriter(gormSink, audit.Config{
		BatchSize: 1, FlushInterval: 100 * time.Millisecond,
	}, audit.Options{})
	t.Cleanup(func() {
		closeCtx, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		_ = auditWriter.Close(closeCtx)
	})

	gw, err := gateway.New(gateway.Deps{
		Registry:  newTestRegistry(),
		Snapshots: holder,
		Upstream:  upClient,
		Recorder:  auditWriter,
	})
	require.NoError(t, err)

	// 发送含哨兵的请求
	body := `{"model":"m","state":"` + sentinel + ` badword","questions":{"q1":{"type":"noul","instructions":"?"}}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(trace.WithContext(req.Context(), testTrace))
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// 等待写入器排空
	flushCtx, flushCancel := context.WithTimeout(ctx, 5*time.Second)
	defer flushCancel()
	for {
		s := auditWriter.Stats()
		if s.Written >= 1 {
			break
		}
		select {
		case <-flushCtx.Done():
			t.Fatal("审计写入超时")
		case <-time.After(100 * time.Millisecond):
		}
	}

	// 查询审计表，断言所有文本列不含哨兵
	type row struct {
		TraceID         string `gorm:"column:trace_id"`
		Protocol        string `gorm:"column:protocol"`
		RouteState      string `gorm:"column:route_state"`
		RouteReason     string `gorm:"column:route_reason"`
		UpstreamModel   string `gorm:"column:upstream_model"`
		MatchedRuleIDs  string `gorm:"column:matched_rule_ids"`
		CategoryCodes   string `gorm:"column:category_codes"`
		QuestionResults string `gorm:"column:question_results"`
	}
	var rows []row
	require.NoError(t, st.DB.Raw("SELECT trace_id,protocol,route_state,route_reason,upstream_model,matched_rule_ids::text,category_codes::text,question_results::text FROM audit_events").Scan(&rows).Error)
	require.NotEmpty(t, rows, "审计表应有记录")
	for i, r := range rows {
		for colName, val := range map[string]string{
			"trace_id":         r.TraceID,
			"protocol":         r.Protocol,
			"route_state":      r.RouteState,
			"route_reason":     r.RouteReason,
			"upstream_model":   r.UpstreamModel,
			"matched_rule_ids": r.MatchedRuleIDs,
			"category_codes":   r.CategoryCodes,
			"question_results": r.QuestionResults,
		} {
			assert.NotContains(t, val, sentinel,
				"审计表第%d行列%q不应含哨兵", i+1, colName)
		}
	}
}
