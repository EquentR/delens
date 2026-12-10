// Package auditgc 实现分层审计事件（long / short 及触发载荷子表）的后台周期调度与手动清理运行器。
package auditgc

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/store"
)

// Clock 抽象时间获取与定时器，便于单元测试注入确定性时钟。
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// PolicyLoader 读取当前生效的审计保留配置。*store.SettingsStore 满足该接口。
type PolicyLoader interface {
	GetAuditSettings(ctx context.Context) (store.AuditSettings, error)
}

// Executor 执行一轮分批分层审计清理。*store.AuditGCStore 满足该接口。
type Executor interface {
	Execute(ctx context.Context, params store.AuditGCParams) (store.AuditGCResult, error)
}

// Config 控制后台 GC 调度周期、批量大小与单轮超时。
type Config struct {
	Interval     time.Duration
	InitialDelay time.Duration
	BatchSize    int
	MaxBatches   int
	BatchPause   time.Duration
	RunTimeout   time.Duration
	Clock        Clock
}

// DefaultConfig 返回分层 GC 运行器的默认配置。
func DefaultConfig() Config {
	return Config{
		Interval:     15 * time.Minute,
		InitialDelay: 30 * time.Second,
		BatchSize:    1000,
		MaxBatches:   500,
		BatchPause:   50 * time.Millisecond,
		RunTimeout:   2 * time.Minute,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.Interval <= 0 {
		c.Interval = d.Interval
	}
	if c.InitialDelay < 0 {
		c.InitialDelay = d.InitialDelay
	}
	if c.BatchSize <= 0 {
		c.BatchSize = d.BatchSize
	}
	if c.MaxBatches <= 0 {
		c.MaxBatches = d.MaxBatches
	}
	if c.BatchPause < 0 {
		c.BatchPause = d.BatchPause
	}
	if c.RunTimeout <= 0 {
		c.RunTimeout = d.RunTimeout
	}
	if c.Clock == nil {
		c.Clock = realClock{}
	}
	return c
}

// Runner 协调周期性后台 GC 与管理员手动立即触发，并支持多实例互斥与优雅退出。
type Runner struct {
	cfg    Config
	loader PolicyLoader
	exec   Executor
	logger *zap.Logger

	baseCtx    context.Context
	cancelBase context.CancelFunc

	lifecycleMu sync.Mutex
	started     bool
	closed      bool
	stop        chan struct{}
	done        chan struct{}

	runMu  sync.Mutex
	execWG sync.WaitGroup
}

// NewRunner 创建分层 GC 运行器。调用 Start 启动后台周期调度，或直接调用 RunNow 手动触发。
func NewRunner(cfg Config, loader PolicyLoader, exec Executor, logger *zap.Logger) *Runner {
	if logger == nil {
		logger = zap.NewNop()
	}
	baseCtx, cancelBase := context.WithCancel(context.Background())
	return &Runner{
		cfg:        cfg.withDefaults(),
		loader:     loader,
		exec:       exec,
		logger:     logger,
		baseCtx:    baseCtx,
		cancelBase: cancelBase,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
}

// Start 启动后台周期调度协程（幂等；若已 Close 则不再启动）。
func (r *Runner) Start() {
	r.lifecycleMu.Lock()
	defer r.lifecycleMu.Unlock()
	if r.started || r.closed {
		return
	}
	r.started = true
	go r.loop()
}

// RunNow 立即以 manual 触发执行一轮分层审计清理。若已有清理任务在执行则返回 store.ErrAuditGCAlreadyRunning。
func (r *Runner) RunNow(ctx context.Context) (store.AuditGCResult, error) {
	return r.execute(ctx, "manual")
}

// Close 停止周期调度并取消在途清理，等待后台协程与在途执行在 ctx 期限内退出。可重复调用。
func (r *Runner) Close(ctx context.Context) error {
	r.lifecycleMu.Lock()
	if !r.closed {
		r.closed = true
		close(r.stop)
	}
	started := r.started
	r.lifecycleMu.Unlock()

	r.cancelBase()

	doneAll := make(chan struct{})
	go func() {
		if started {
			<-r.done
		}
		r.execWG.Wait()
		close(doneAll)
	}()

	select {
	case <-doneAll:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) loop() {
	defer close(r.done)

	wait := r.cfg.InitialDelay
	if wait <= 0 {
		wait = r.cfg.Interval
	}
	for {
		select {
		case <-r.stop:
			return
		case <-r.cfg.Clock.After(wait):
		}
		wait = r.cfg.Interval

		res, err := r.execute(r.baseCtx, "scheduled")
		switch {
		case err == nil:
			if res.DeletedLong > 0 || res.DeletedShort > 0 || res.DeletedPayloads > 0 {
				r.logger.Info("分层审计 GC 完成",
					zap.Int64("清理长期条数", res.DeletedLong),
					zap.Int64("清理短期条数", res.DeletedShort),
					zap.Int64("清理载荷条数", res.DeletedPayloads),
					zap.Int64("耗时毫秒", res.DurationMS),
				)
			}
		case errors.Is(err, store.ErrAuditGCAlreadyRunning):
			r.logger.Debug("本轮分层审计 GC 已跳过（其他实例或手动任务正在执行）")
		case errors.Is(err, context.Canceled):
			return
		default:
			r.logger.Warn("分层审计 GC 执行失败", zap.Error(err))
		}
	}
}

func (r *Runner) execute(ctx context.Context, trigger string) (store.AuditGCResult, error) {
	if r.baseCtx.Err() != nil {
		return store.AuditGCResult{Trigger: trigger}, context.Canceled
	}
	if !r.runMu.TryLock() {
		return store.AuditGCResult{Trigger: trigger, SkippedLocked: true}, store.ErrAuditGCAlreadyRunning
	}
	r.execWG.Add(1)
	defer func() {
		r.execWG.Done()
		r.runMu.Unlock()
	}()

	runCtx, cancel := context.WithTimeout(r.baseCtx, r.cfg.RunTimeout)
	defer cancel()
	if ctx != nil && ctx != r.baseCtx && ctx.Done() != nil {
		stopAfter := context.AfterFunc(ctx, cancel)
		defer stopAfter()
	}

	policy, err := r.loader.GetAuditSettings(runCtx)
	if err != nil {
		return store.AuditGCResult{Trigger: trigger}, err
	}
	if trigger == "scheduled" && policy.RetentionLongDays == 0 && policy.RetentionShortDays == 0 {
		return store.AuditGCResult{Trigger: trigger}, nil
	}

	return r.exec.Execute(runCtx, store.AuditGCParams{
		Now:        r.cfg.Clock.Now().UTC(),
		Trigger:    trigger,
		LongDays:   policy.RetentionLongDays,
		ShortDays:  policy.RetentionShortDays,
		BatchSize:  r.cfg.BatchSize,
		MaxBatches: r.cfg.MaxBatches,
		BatchPause: r.cfg.BatchPause,
	})
}
