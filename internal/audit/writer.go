package audit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// Recorder 是审计事件的接收方，供路由与网关依赖。Emit 必须不阻塞、不返回错误。
type Recorder interface {
	Emit(Event)
}

// DiscardRecorder 丢弃全部事件，供不关心审计的测试与装配使用。
type DiscardRecorder struct{}

// Emit 实现 Recorder。
func (DiscardRecorder) Emit(Event) {}

// Sink 是批量持久化事件的后端。生产实现见 NewGormSink；测试可注入替身。
type Sink interface {
	WriteBatch(ctx context.Context, events []Event) error
}

// Clock 抽象时间，便于测试注入。
type Clock interface {
	Now() time.Time
	// After 与 time.After 语义一致。
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Config 是写入器配置。零值字段使用 DefaultConfig 中的对应值。
type Config struct {
	// LongCap、ShortCap 是两级队列容量。
	LongCap, ShortCap int
	// BatchSize 是单次写入的最大事件数；队列积压达到该值时立即唤醒写入。
	BatchSize int
	// FlushInterval 是未达批量时的最长等待间隔。
	FlushInterval time.Duration
	// MaxRetries 是首次失败后的最大重试次数（不含首次）。负数表示不重试。
	MaxRetries int
	// RetryBackoff 是首次重试前的退避，其后每次翻倍。
	RetryBackoff time.Duration
	// WriteTimeout 是单次写入尝试的超时。
	WriteTimeout time.Duration
	// DropWarnInterval 是丢弃告警日志的最小间隔，避免满载时刷屏。
	DropWarnInterval time.Duration
}

// DefaultConfig 返回默认配置。这些值只是起步值，未经基准测试确认（规格 §8）。
func DefaultConfig() Config {
	return Config{
		LongCap:          4096,
		ShortCap:         4096,
		BatchSize:        100,
		FlushInterval:    time.Second,
		MaxRetries:       3,
		RetryBackoff:     200 * time.Millisecond,
		WriteTimeout:     5 * time.Second,
		DropWarnInterval: 10 * time.Second,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.LongCap <= 0 {
		c.LongCap = d.LongCap
	}
	if c.ShortCap <= 0 {
		c.ShortCap = d.ShortCap
	}
	if c.BatchSize <= 0 {
		c.BatchSize = d.BatchSize
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = d.FlushInterval
	}
	if c.RetryBackoff <= 0 {
		c.RetryBackoff = d.RetryBackoff
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = d.WriteTimeout
	}
	if c.DropWarnInterval <= 0 {
		c.DropWarnInterval = d.DropWarnInterval
	}
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	}
	return c
}

// Options 是写入器的可选依赖。
type Options struct {
	Logger *zap.Logger
	Clock  Clock
}

// Stats 是写入器的累计计数快照。
type Stats struct {
	// Written 是成功写入的事件数。
	Written int64
	// QueueDropped 是因队列满载（或关闭后到达）被丢弃的事件数，按层级。
	QueueDropped DropCounts
	// WriteDropped 是写入重试耗尽（或关闭期限到达）后被丢弃的事件数，按层级。
	WriteDropped DropCounts
}

// ErrDrainIncomplete 表示关闭期限到达时仍有事件未写出（已计入 WriteDropped）。
var ErrDrainIncomplete = errors.New("审计写入器关闭期限已到，仍有事件未写出")

// Writer 是带有界队列的后台批量写入器，实现 Recorder。
// 尽力而为：满载丢弃、重试耗尽丢弃，均计数并以中文日志告警。
type Writer struct {
	sink   Sink
	cfg    Config
	logger *zap.Logger
	clock  Clock
	queue  *Queue

	wake chan struct{}
	stop chan struct{}
	done chan struct{}

	baseCtx    context.Context
	cancelBase context.CancelFunc
	stopOnce   sync.Once
	closed     atomic.Bool
	// drainIncomplete 表示关闭期限到达，至少有一个事件因此未写出。
	drainIncomplete atomic.Bool

	lastDropWarn atomic.Int64 // 上次丢弃告警的 UnixNano，0 表示从未告警

	mu    sync.Mutex
	stats Stats
}

// NewWriter 创建写入器并启动后台 goroutine；用完须调用 Close。
func NewWriter(sink Sink, cfg Config, opts Options) *Writer {
	cfg = cfg.withDefaults()
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &Writer{
		sink:       sink,
		cfg:        cfg,
		logger:     opts.Logger,
		clock:      opts.Clock,
		queue:      NewQueue(cfg.LongCap, cfg.ShortCap),
		wake:       make(chan struct{}, 1),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
		baseCtx:    ctx,
		cancelBase: cancel,
	}
	go w.run()
	return w
}

// Emit 实现 Recorder：补全并入队，永不阻塞。
func (w *Writer) Emit(e Event) {
	e = e.Normalize(w.clock.Now())
	if w.closed.Load() {
		w.countClosedDrop(PushResult{
			DroppedLong:  b2i(e.RetentionTier == TierLong),
			DroppedShort: b2i(e.RetentionTier != TierLong),
		})
		return
	}
	if res := w.queue.Push(e); res != (PushResult{}) {
		w.warnQueueDrop()
	}
	if w.queue.Len() >= w.cfg.BatchSize {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
}

// Stats 返回累计计数快照。
func (w *Writer) Stats() Stats {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.stats
	qd := w.queue.Dropped()
	s.QueueDropped.Long += qd.Long
	s.QueueDropped.Short += qd.Short
	return s
}

// Close 停止接收新事件并在 ctx 期限内排空队列。期限到达时取消进行中的写入，
// 剩余事件计入 WriteDropped，并返回 ErrDrainIncomplete。可重复调用。
func (w *Writer) Close(ctx context.Context) error {
	w.stopOnce.Do(func() {
		w.closed.Store(true)
		close(w.stop)
	})
	select {
	case <-w.done:
	case <-ctx.Done():
		w.cancelBase()
		<-w.done
	}
	w.cancelBase()
	if w.drainIncomplete.Load() {
		return ErrDrainIncomplete
	}
	return nil
}

func (w *Writer) run() {
	defer close(w.done)
	for {
		select {
		case <-w.wake:
		case <-w.clock.After(w.cfg.FlushInterval):
		case <-w.stop:
			w.flushAll()
			w.discardRemaining()
			return
		}
		w.flushAll()
	}
}

// flushAll 反复取批写入直到队列为空，或基础上下文被取消。
func (w *Writer) flushAll() {
	for w.baseCtx.Err() == nil {
		batch := w.queue.PopBatch(w.cfg.BatchSize)
		if len(batch) == 0 {
			return
		}
		w.writeWithRetry(batch)
	}
}

// discardRemaining 在关闭期限到达后丢弃剩余事件并计数。
func (w *Writer) discardRemaining() {
	rest := w.queue.PopBatch(int(^uint(0) >> 1))
	if len(rest) == 0 {
		return
	}
	w.drainIncomplete.Store(true)
	w.addWriteDropped(rest)
	w.logger.Warn("审计写入器关闭期限已到，剩余事件已丢弃", zap.Int("丢弃数量", len(rest)))
}

func (w *Writer) writeWithRetry(batch []Event) {
	var err error
	backoff := w.cfg.RetryBackoff
	for attempt := 0; ; attempt++ {
		err = w.writeOnce(batch)
		if err == nil {
			w.mu.Lock()
			w.stats.Written += int64(len(batch))
			w.mu.Unlock()
			return
		}
		if w.baseCtx.Err() != nil {
			w.drainIncomplete.Store(true)
			break
		}
		if attempt >= w.cfg.MaxRetries {
			break
		}
		w.logger.Warn("审计事件写入失败，将退避后重试",
			zap.Int("已尝试次数", attempt+1), zap.Duration("退避", backoff), zap.Error(err))
		select {
		case <-w.clock.After(backoff):
		case <-w.baseCtx.Done():
		}
		backoff *= 2
	}
	w.addWriteDropped(batch)
	w.logger.Error("审计事件写入失败且重试耗尽，事件已丢弃（尽力而为）",
		zap.Int("丢弃数量", len(batch)), zap.Error(err))
}

func (w *Writer) writeOnce(batch []Event) error {
	ctx, cancel := context.WithTimeout(w.baseCtx, w.cfg.WriteTimeout)
	defer cancel()
	return w.sink.WriteBatch(ctx, batch)
}

func (w *Writer) addWriteDropped(events []Event) {
	w.mu.Lock()
	for _, e := range events {
		if e.RetentionTier == TierLong {
			w.stats.WriteDropped.Long++
		} else {
			w.stats.WriteDropped.Short++
		}
	}
	w.mu.Unlock()
}

// countClosedDrop 记录关闭后到达而被拒收的事件（队列自身的丢弃由 Queue 计数）。
func (w *Writer) countClosedDrop(res PushResult) {
	w.mu.Lock()
	w.stats.QueueDropped.Long += int64(res.DroppedLong)
	w.stats.QueueDropped.Short += int64(res.DroppedShort)
	w.mu.Unlock()
}

// warnQueueDrop 在队列发生丢弃时输出中文告警，按 DropWarnInterval 限频；
// 仅做原子操作与一次日志调用，不阻塞 Emit。
func (w *Writer) warnQueueDrop() {
	now := w.clock.Now().UnixNano()
	last := w.lastDropWarn.Load()
	if last != 0 && now-last < int64(w.cfg.DropWarnInterval) {
		return
	}
	if !w.lastDropWarn.CompareAndSwap(last, now) {
		return
	}
	d := w.queue.Dropped()
	w.logger.Warn("审计队列已满，事件被丢弃（尽力而为，短期事件优先丢弃）",
		zap.Int64("长期事件累计丢弃", d.Long), zap.Int64("短期事件累计丢弃", d.Short))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
