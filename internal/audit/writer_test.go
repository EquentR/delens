package audit_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
)

// ---- 测试替身 ----

type fakeClock struct {
	mu       sync.Mutex
	now      time.Time
	timers   []*fakeTimer
	requests []time.Duration
	// autoFire 返回 true 的定时请求立即触发（用于退避），其余需 Advance 触发。
	autoFire func(time.Duration) bool
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, d)
	ch := make(chan time.Time, 1)
	if c.autoFire != nil && c.autoFire(d) {
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, &fakeTimer{at: c.now.Add(d), ch: ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	kept := c.timers[:0]
	for _, tm := range c.timers {
		if !tm.at.After(c.now) {
			tm.ch <- c.now
		} else {
			kept = append(kept, tm)
		}
	}
	c.timers = kept
}

func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func (c *fakeClock) requested() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.requests...)
}

type fakeSink struct {
	mu        sync.Mutex
	batches   [][]audit.Event
	calls     int
	failFirst int   // 前 N 次调用失败
	failErr   error // 非 nil 时全部失败
	block     chan struct{}
}

func (s *fakeSink) WriteBatch(ctx context.Context, events []audit.Event) error {
	s.mu.Lock()
	s.calls++
	n := s.calls
	block := s.block
	failErr, failFirst := s.failErr, s.failFirst
	s.mu.Unlock()

	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if failErr != nil {
		return failErr
	}
	if n <= failFirst {
		return errors.New("模拟写入失败")
	}
	s.mu.Lock()
	s.batches = append(s.batches, append([]audit.Event(nil), events...))
	s.mu.Unlock()
	return nil
}

func (s *fakeSink) written() []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []audit.Event
	for _, b := range s.batches {
		out = append(out, b...)
	}
	return out
}

func (s *fakeSink) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func newTestWriter(t *testing.T, sink audit.Sink, cfg audit.Config, clk *fakeClock) (*audit.Writer, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	w := audit.NewWriter(sink, cfg, audit.Options{Logger: zap.New(core), Clock: clk})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = w.Close(ctx)
	})
	return w, logs
}

func baseCfg() audit.Config {
	return audit.Config{
		LongCap: 100, ShortCap: 100, BatchSize: 3, FlushInterval: time.Hour,
		MaxRetries: 2, RetryBackoff: 10 * time.Millisecond, WriteTimeout: time.Second,
		DropWarnInterval: 10 * time.Second,
	}
}

const eventually = 2 * time.Second

// ---- 用例 ----

func TestWriter_达到批量大小即写入(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{}
	w, _ := newTestWriter(t, sink, baseCfg(), clk)

	for _, id := range []string{"a", "b", "c"} {
		w.Emit(shortEv(id))
	}
	require.Eventually(t, func() bool { return len(sink.written()) == 3 }, eventually, time.Millisecond)
	assert.Equal(t, int64(3), w.Stats().Written)
}

func TestWriter_按间隔写入未满批次(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{}
	w, _ := newTestWriter(t, sink, baseCfg(), clk)

	w.Emit(shortEv("a"))
	require.Eventually(t, func() bool { return clk.pending() >= 1 }, eventually, time.Millisecond)
	assert.Empty(t, sink.written(), "间隔未到不应写入")

	clk.Advance(time.Hour)
	require.Eventually(t, func() bool { return len(sink.written()) == 1 }, eventually, time.Millisecond)
}

func TestWriter_Emit补全层级与时间(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{}
	w, _ := newTestWriter(t, sink, baseCfg(), clk)

	// 调用方给错层级、非法追踪 ID：写入前应被纠正。
	w.Emit(audit.Event{RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierShort, TraceID: "bad id\n"})
	require.NoError(t, w.Close(context.Background()))

	got := sink.written()
	require.Len(t, got, 1)
	assert.Equal(t, audit.TierLong, got[0].RetentionTier)
	assert.Empty(t, got[0].TraceID)
	assert.Equal(t, clk.Now(), got[0].CreatedAt)
}

func TestWriter_失败退避重试后成功(t *testing.T) {
	clk := newFakeClock()
	clk.autoFire = func(d time.Duration) bool { return d != time.Hour }
	sink := &fakeSink{failFirst: 2}
	w, _ := newTestWriter(t, sink, baseCfg(), clk)

	for _, id := range []string{"a", "b", "c"} {
		w.Emit(longEv(id))
	}
	require.Eventually(t, func() bool { return len(sink.written()) == 3 }, eventually, time.Millisecond)
	assert.Equal(t, 3, sink.callCount())
	// 退避翻倍：10ms、20ms（另含一个 FlushInterval 的 1h 请求）。
	var backoffs []time.Duration
	for _, d := range clk.requested() {
		if d != time.Hour {
			backoffs = append(backoffs, d)
		}
	}
	assert.Equal(t, []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}, backoffs)
	st := w.Stats()
	assert.Equal(t, int64(3), st.Written)
	assert.Equal(t, audit.DropCounts{}, st.WriteDropped)
}

func TestWriter_重试耗尽后丢弃并按层级计数(t *testing.T) {
	clk := newFakeClock()
	clk.autoFire = func(d time.Duration) bool { return d != time.Hour }
	sink := &fakeSink{failErr: errors.New("数据库不可用")}
	w, logs := newTestWriter(t, sink, baseCfg(), clk)

	w.Emit(longEv("l1"))
	w.Emit(shortEv("s1"))
	w.Emit(shortEv("s2"))
	require.Eventually(t, func() bool { return w.Stats().WriteDropped.Short == 2 }, eventually, time.Millisecond)

	assert.Equal(t, 3, sink.callCount(), "首次 + MaxRetries(2) 次重试")
	st := w.Stats()
	assert.Equal(t, audit.DropCounts{Long: 1, Short: 2}, st.WriteDropped)
	assert.Equal(t, int64(0), st.Written)
	assert.NotEmpty(t, logs.FilterMessageSnippet("重试耗尽").All(), "丢弃须以中文日志告警")
}

func TestWriter_写入器停滞时Emit仍快速返回(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{block: make(chan struct{})}
	cfg := baseCfg()
	cfg.LongCap, cfg.ShortCap = 50, 50
	w, logs := newTestWriter(t, sink, cfg, clk)

	const n = 20000
	start := time.Now()
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			w.Emit(longEv("l"))
		} else {
			w.Emit(shortEv("s"))
		}
	}
	elapsed := time.Since(start)

	// 数量级断言：平均每次 Emit 远低于 100µs（真实值预期为微秒级以下）。
	assert.Less(t, elapsed, n*100*time.Microsecond, "停滞时 Emit 不得被写入阻塞")

	st := w.Stats()
	assert.Positive(t, st.QueueDropped.Short, "满载应丢弃短期事件")
	assert.Positive(t, st.QueueDropped.Long, "长期事件在两级都满后也会被丢弃")
	assert.Equal(t, 1, len(logs.FilterMessageSnippet("审计队列已满").All()), "首次丢弃必须告警，其后限频")
	close(sink.block)
}

func TestWriter_丢弃告警按间隔限频(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{block: make(chan struct{})}
	cfg := baseCfg()
	cfg.LongCap, cfg.ShortCap, cfg.BatchSize = 1, 1, 1000
	w, logs := newTestWriter(t, sink, cfg, clk)

	for i := 0; i < 10; i++ {
		w.Emit(shortEv("s"))
	}
	assert.Len(t, logs.FilterMessageSnippet("审计队列已满").All(), 1)

	clk.Advance(11 * time.Second)
	w.Emit(shortEv("s"))
	warns := logs.FilterMessageSnippet("审计队列已满").All()
	require.Len(t, warns, 2)
	fields := warns[1].ContextMap()
	assert.Equal(t, int64(0), fields["长期事件累计丢弃"])
	assert.Positive(t, fields["短期事件累计丢弃"])
	close(sink.block)
}

func TestWriter_关闭时排空队列(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{}
	cfg := baseCfg()
	cfg.BatchSize = 100
	w, _ := newTestWriter(t, sink, cfg, clk)

	for _, id := range []string{"a", "b", "c", "d", "e"} {
		w.Emit(shortEv(id))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, w.Close(ctx))
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, ids(sink.written()))
	assert.Equal(t, int64(5), w.Stats().Written)
}

func TestWriter_关闭期限到达时返回错误并计入丢弃(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{block: make(chan struct{})} // 永不放行，仅响应 ctx 取消
	cfg := baseCfg()
	cfg.BatchSize = 2
	w, _ := newTestWriter(t, sink, cfg, clk)

	for _, id := range []string{"l1", "l2", "l3", "l4"} {
		w.Emit(longEv(id))
	}
	require.Eventually(t, func() bool { return sink.callCount() >= 1 }, eventually, time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := w.Close(ctx)
	assert.ErrorIs(t, err, audit.ErrDrainIncomplete)
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, int64(4), w.Stats().WriteDropped.Long, "进行中的批次与剩余事件均计入丢弃")
}

func TestWriter_关闭后Emit不阻塞不panic且计数(t *testing.T) {
	clk := newFakeClock()
	sink := &fakeSink{}
	w, _ := newTestWriter(t, sink, baseCfg(), clk)
	require.NoError(t, w.Close(context.Background()))
	require.NoError(t, w.Close(context.Background()), "Close 可重复调用")

	w.Emit(longEv("l"))
	w.Emit(shortEv("s"))
	assert.Equal(t, audit.DropCounts{Long: 1, Short: 1}, w.Stats().QueueDropped)
	assert.Empty(t, sink.written())
}

func TestDiscardRecorder(t *testing.T) {
	var r audit.Recorder = audit.DiscardRecorder{}
	r.Emit(longEv("x"))
}
