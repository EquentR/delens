package auditgc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/auditgc"
	"github.com/EquentR/delens/internal/store"
)

type fakePolicyLoader struct {
	mu     sync.Mutex
	policy store.AuditSettings
	err    error
	calls  int
}

func (f *fakePolicyLoader) GetAuditSettings(context.Context) (store.AuditSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.policy, f.err
}

type fakeExecutor struct {
	mu      sync.Mutex
	calls   []store.AuditGCParams
	res     store.AuditGCResult
	err     error
	started chan struct{}
	release chan struct{}
}

func (f *fakeExecutor) Execute(ctx context.Context, params store.AuditGCParams) (store.AuditGCResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, params)
	started := f.started
	release := f.release
	f.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return store.AuditGCResult{Trigger: params.Trigger}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	res := f.res
	res.Trigger = params.Trigger
	return res, f.err
}

func (f *fakeExecutor) recorded() []store.AuditGCParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.AuditGCParams(nil), f.calls...)
}

type fakeClock struct {
	mu   sync.Mutex
	now  time.Time
	ch   chan time.Time
	wait chan struct{}
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{
		now:  now,
		ch:   make(chan time.Time, 8),
		wait: make(chan struct{}, 8),
	}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(time.Duration) <-chan time.Time {
	select {
	case c.wait <- struct{}{}:
	default:
	}
	return c.ch
}

func (c *fakeClock) tick() {
	c.mu.Lock()
	c.now = c.now.Add(15 * time.Minute)
	t := c.now
	c.mu.Unlock()
	c.ch <- t
}

func TestRunner_手动执行与零天禁用语义(t *testing.T) {
	loader := &fakePolicyLoader{
		policy: store.AuditSettings{RetentionLongDays: 180, RetentionShortDays: 3},
	}
	exec := &fakeExecutor{
		res: store.AuditGCResult{DeletedLong: 2, DeletedShort: 5, DeletedPayloads: 1},
	}
	clk := newFakeClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))

	r := auditgc.NewRunner(auditgc.Config{
		Interval:     15 * time.Minute,
		InitialDelay: 10 * time.Second,
		BatchSize:    250,
		MaxBatches:   20,
		BatchPause:   0,
		RunTimeout:   time.Minute,
		Clock:        clk,
	}, loader, exec, zap.NewNop())

	res, err := r.RunNow(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "manual", res.Trigger)
	assert.Equal(t, int64(5), res.DeletedShort)

	calls := exec.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, "manual", calls[0].Trigger)
	assert.Equal(t, 180, calls[0].LongDays)
	assert.Equal(t, 3, calls[0].ShortDays)
	assert.Equal(t, 250, calls[0].BatchSize)
	assert.Equal(t, 20, calls[0].MaxBatches)

	// 即使长/短期均为 0，手动触发仍执行一次以更新状态。
	loader.mu.Lock()
	loader.policy = store.AuditSettings{RetentionLongDays: 0, RetentionShortDays: 0}
	loader.mu.Unlock()
	_, err = r.RunNow(context.Background())
	require.NoError(t, err)
	assert.Len(t, exec.recorded(), 2)
}

func TestRunner_周期调度与零天跳过(t *testing.T) {
	loader := &fakePolicyLoader{
		policy: store.AuditSettings{RetentionLongDays: 0, RetentionShortDays: 0},
	}
	exec := &fakeExecutor{}
	clk := newFakeClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))

	r := auditgc.NewRunner(auditgc.Config{
		Interval:     15 * time.Minute,
		InitialDelay: time.Second,
		Clock:        clk,
	}, loader, exec, zap.NewNop())
	r.Start()
	defer func() { _ = r.Close(context.Background()) }()

	// 等待首次定时器注册，触发一次 tick（此时 LongDays=0 && ShortDays=0，应跳过 Execute）。
	<-clk.wait
	clk.tick()
	<-clk.wait
	assert.Empty(t, exec.recorded())

	// 开启短期保留后触发下次 tick，应执行 scheduled。
	loader.mu.Lock()
	loader.policy = store.AuditSettings{RetentionLongDays: 180, RetentionShortDays: 3}
	loader.mu.Unlock()

	clk.tick()
	<-clk.wait
	calls := exec.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, "scheduled", calls[0].Trigger)
}

func TestRunner_并发触发冲突与优雅关闭取消(t *testing.T) {
	loader := &fakePolicyLoader{
		policy: store.AuditSettings{RetentionLongDays: 180, RetentionShortDays: 3},
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	exec := &fakeExecutor{
		started: started,
		release: release,
	}

	r := auditgc.NewRunner(auditgc.DefaultConfig(), loader, exec, zap.NewNop())

	doneFirst := make(chan error, 1)
	go func() {
		_, err := r.RunNow(context.Background())
		doneFirst <- err
	}()

	<-started

	// 第二次并发触发立即返回 ErrAuditGCAlreadyRunning。
	_, err := r.RunNow(context.Background())
	assert.ErrorIs(t, err, store.ErrAuditGCAlreadyRunning)

	// Close 应取消在途执行并快速返回。
	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, r.Close(closeCtx))

	err = <-doneFirst
	assert.ErrorIs(t, err, context.Canceled)
}
