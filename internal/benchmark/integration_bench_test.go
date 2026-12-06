//go:build integration

package benchmark

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// openBenchStore 为基准测试创建临时 PostgreSQL 库并完成全部迁移（测试结束自动清理）。
func openBenchStore(b *testing.B) *store.Store {
	b.Helper()
	dsn := os.Getenv(storetest.EnvURL)
	if dsn == "" {
		if os.Getenv("CI") != "" {
			b.Fatalf("CI 环境缺少 %s，集成基准测试不得静默跳过", storetest.EnvURL)
		}
		b.Skipf("未设置 %s，跳过 PostgreSQL 集成基准测试", storetest.EnvURL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		b.Fatalf("连接测试 PostgreSQL 服务器失败：%v", err)
	}
	defer admin.Close()

	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		b.Fatalf("生成随机库名失败：%v", err)
	}
	dbName := "delens_bench_" + hex.EncodeToString(raw[:])
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		b.Fatalf("创建基准临时库失败：%v", err)
	}
	b.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		cleaner, err := sql.Open("pgx", dsn)
		if err != nil {
			return
		}
		defer cleaner.Close()
		_, _ = cleaner.ExecContext(dropCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	})

	u, err := url.Parse(dsn)
	if err != nil {
		b.Fatalf("解析 %s 失败：%v", storetest.EnvURL, err)
	}
	u.Path = "/" + dbName

	s, err := store.Open(ctx, store.Config{DatabaseURL: u.String(), MaxConns: 8})
	if err != nil {
		b.Fatalf("打开基准临时库失败：%v", err)
	}
	b.Cleanup(func() { _ = s.Close() })

	if err := store.MigrateUp(ctx, s); err != nil {
		b.Fatalf("执行基准临时库迁移失败：%v", err)
	}
	return s
}

// BenchmarkPGHotReload_300Rules5Cats 测量 300 规则（含 250 关键词 + 20 正则 + 30 白名单）+ 5 自定义分类在 PostgreSQL 16 下的热更新延迟。
func BenchmarkPGHotReload_300Rules5Cats(b *testing.B) {
	s := openBenchStore(b)
	ctx := context.Background()
	cs := store.NewConfigStore(s)

	cfgSet := store.ConfigSet{
		Rules:         buildP1Rules(250), // 250 kw + 20 regex + 30 allow = 300 条规则
		Categories:    buildP1Categories(),
		Profiles:      buildP1Profiles(),
		InjectionMode: domain.InjectionModeAppend,
	}
	if _, err := cs.Apply(ctx, cfgSet, store.ApplyOptions{PruneRules: true, PruneCategories: true, PruneProfiles: true}); err != nil {
		b.Fatalf("写入基准配置集失败：%v", err)
	}

	b.Run("Load_And_TryReplace", func(b *testing.B) {
		var holder snapshot.Holder
		samples := make([]int64, 0, min(b.N, 512))
		step := max(1, b.N/512)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			t0 := time.Now()
			st, err := cs.Load(ctx)
			if err != nil {
				b.Fatalf("Load 失败：%v", err)
			}
			var blindRate float64
			if st.Config.BlindSampleRate != nil {
				blindRate = *st.Config.BlindSampleRate
			}
			res := holder.TryReplace(st.Version, snapshot.Input{
				Rules:                   st.Config.Rules,
				Categories:              st.Config.Categories,
				Profiles:                st.Config.Profiles,
				InjectionMode:           st.Config.InjectionMode,
				BlindSampleRate:         blindRate,
				CaptureTriggeredPayload: st.Config.CaptureTriggeredPayload,
			})
			if res.Failed() {
				b.Fatalf("TryReplace 失败：%v", res.RuleErrors)
			}
			if i%step == 0 {
				samples = append(samples, time.Since(t0).Nanoseconds())
			}
		}
		b.StopTimer()
		reportP99Metric(b, samples)
	})

	b.Run("Apply_Notify_EndToEnd", func(b *testing.B) {
		var holder snapshot.Holder
		l, err := reload.New(reload.Options{
			Source: reload.NewStoreSource(cs),
			Holder: &holder,
			Dial: func(dctx context.Context) (reload.Conn, error) {
				return s.DialNotify(dctx, store.RulesChannel)
			},
			CoalesceWindow:    20 * time.Millisecond,
			ReconcileInterval: time.Hour,
		})
		if err != nil {
			b.Fatalf("创建监听器失败：%v", err)
		}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- l.Run(runCtx) }()
		b.Cleanup(func() {
			cancel()
			<-done
		})

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if snap := holder.Load(); snap != nil && snap.Version >= 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if holder.Load() == nil {
			b.Fatal("监听器未完成初始加载")
		}

		// 准备独立的配置拷贝与可交替更新的规则切片，避免覆盖外层基准夹具。
		baseRules := cfgSet.Rules
		localCfg := cfgSet
		samples := make([]int64, 0, b.N)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			updated := append([]rules.Definition(nil), baseRules...)
			updated[0].Pattern = fmt.Sprintf("hot_reload_kw_%d", i)
			localCfg.Rules = updated
			b.StartTimer()

			t0 := time.Now()
			sum, err := cs.Apply(ctx, localCfg, store.ApplyOptions{PruneRules: true, PruneCategories: true, PruneProfiles: true})
			if err != nil {
				b.Fatalf("Apply 失败：%v", err)
			}
			waitDeadline := time.Now().Add(5 * time.Second)
			for holder.Load().Version < sum.Version {
				if time.Now().After(waitDeadline) {
					b.Fatalf("等待快照推进到版本 %d 超时", sum.Version)
				}
				time.Sleep(time.Millisecond)
			}
			samples = append(samples, time.Since(t0).Nanoseconds())
		}
		b.StopTimer()
		reportP99Metric(b, samples)
	})
}

// BenchmarkAuditWritePG 测量 PostgreSQL 16 下 audit.GormSink 与 audit.Writer 的批量写入吞吐（events/s）。
func BenchmarkAuditWritePG(b *testing.B) {
	s := openBenchStore(b)
	ctx := context.Background()
	sink := audit.NewGormSink(s.DB)

	makeEvents := func(n int) []audit.Event {
		out := make([]audit.Event, n)
		prob := 0.85
		for i := range out {
			out[i] = audit.Event{
				CreatedAt:           time.Now().UTC(),
				TraceID:             fmt.Sprintf("bench-trace-%08d", i),
				Protocol:            domain.ProtocolSystemOne,
				RouteState:          domain.RouteHitUpstream,
				MatchedRuleIDs:      []string{"kw-0001"},
				MatchedRulePatterns: []string{"刷单返利"},
				CategoryCodes:       []string{"c1_fraud", "c3_tone"},
				QuestionResults: []audit.QuestionResult{
					{Code: "c1_fraud", Kind: domain.KindBinary, SourceType: "noul", Probability: &prob, Triggered: true},
				},
				UpstreamModel: "jev-latest",
				LatencyMS:     42,
				RetentionTier: audit.TierLong,
			}
		}
		return out
	}

	for _, batchSize := range []int{100, 500} {
		batch := makeEvents(batchSize)
		b.Run(fmt.Sprintf("GormSink_Batch%d", batchSize), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := sink.WriteBatch(ctx, batch); err != nil {
					b.Fatalf("WriteBatch 失败：%v", err)
				}
			}
			elapsed := b.Elapsed().Seconds()
			if elapsed > 0 {
				b.ReportMetric(float64(b.N*batchSize)/elapsed, "events/s")
			}
		})
	}

	b.Run("AsyncWriter_1000Events", func(b *testing.B) {
		events := makeEvents(1000)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := audit.NewWriter(sink, audit.Config{
				LongCap:       4096,
				ShortCap:      4096,
				BatchSize:     100,
				FlushInterval: 50 * time.Millisecond,
			}, audit.Options{})
			for j := range events {
				w.Emit(events[j])
			}
			drainCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			if err := w.Close(drainCtx); err != nil {
				cancel()
				b.Fatalf("Writer.Close 失败：%v", err)
			}
			cancel()
			st := w.Stats()
			if st.QueueDropped.Long > 0 || st.QueueDropped.Short > 0 || st.WriteDropped.Long > 0 || st.WriteDropped.Short > 0 {
				b.Fatalf("存在丢弃事件：%+v", st)
			}
		}
		elapsed := b.Elapsed().Seconds()
		if elapsed > 0 {
			b.ReportMetric(float64(b.N*1000)/elapsed, "events/s")
		}
	})
}
