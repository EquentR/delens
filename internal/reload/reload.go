// Package reload 负责规则快照的热更新：监听数据库通知，全量重载规则、构建候选快照并原子替换。
//
// 失败（数据库不可读、规则非法、构建失败）只记录告警并保持当前快照；
// 监听连接断开后指数退避重连，重连成功后全量重载（NOTIFY 在断线期间不保证送达）。
package reload

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
)

// Source 是规则来源。Load 必须在一致的读视图中返回规则集版本与全部规则。
type Source interface {
	Load(ctx context.Context) (version int64, defs []rules.Definition, err error)
}

// Conn 是已经 LISTEN 的监听连接。
type Conn interface {
	// WaitForNotification 阻塞直到收到通知（返回载荷）；连接中断或 ctx 取消时返回错误。
	WaitForNotification(ctx context.Context) (payload string, err error)
	Close() error
}

// Clock 抽象时间，便于单元测试注入。
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Options 是监听器的依赖与参数。
type Options struct {
	Source Source
	Holder *snapshot.Holder
	// Dial 建立监听连接并完成 LISTEN。
	Dial func(ctx context.Context) (Conn, error)

	Logger *zap.Logger
	Clock  Clock

	// CoalesceWindow 是通知合并窗口：窗口内的多条通知只触发一次重载（默认 100ms）。
	CoalesceWindow time.Duration
	// ReconcileInterval 是周期对账的间隔，作为通知丢失的兜底（默认 60s）。
	ReconcileInterval time.Duration
	// BackoffInitial、BackoffMax 是重连与失败重试的指数退避下限与上限（默认 500ms、30s）。
	BackoffInitial time.Duration
	BackoffMax     time.Duration
}

// failure 是最近一次重载失败的粗粒度类别，供就绪检查说明原因。
type failure int

const (
	failureNone  failure = iota // 尚无失败记录
	failureLoad                 // 数据库不可读
	failureBuild                // 规则非法，候选快照构建失败
)

// Listener 监听规则变更并维护快照。
type Listener struct {
	opts Options

	mu   sync.Mutex
	last failure
}

// NotReadyError 表示尚无可用的规则快照。ReadyReason 只含粗粒度的中文原因，
// 不含底层错误细节，可以安全地展示在就绪检查的响应中。
type NotReadyError struct {
	reason string
}

func (e *NotReadyError) Error() string { return "规则快照未就绪：" + e.reason }

// ReadyReason 返回可对外展示的未就绪原因。
func (e *NotReadyError) ReadyReason() string { return e.reason }

// Ready 是就绪检查：尚无可用的规则快照时返回 *NotReadyError。
// 一旦构建出首个快照即视为就绪；之后的重载失败只告警并继续使用旧快照，不会撤销就绪。
func (l *Listener) Ready(context.Context) error {
	if l.opts.Holder.Ready() {
		return nil
	}
	l.mu.Lock()
	last := l.last
	l.mu.Unlock()
	switch last {
	case failureLoad:
		return &NotReadyError{reason: "无法读取规则，尚无可用的规则快照（详见服务日志）"}
	case failureBuild:
		return &NotReadyError{reason: "规则非法，无法构建规则快照（详见服务日志）"}
	default:
		return &NotReadyError{reason: "尚未加载规则快照"}
	}
}

func (l *Listener) setFailure(f failure) {
	l.mu.Lock()
	l.last = f
	l.mu.Unlock()
}

// New 校验选项、补全默认值并返回监听器。
func New(opts Options) (*Listener, error) {
	if opts.Source == nil || opts.Holder == nil || opts.Dial == nil {
		return nil, errors.New("reload：Source、Holder、Dial 均为必填")
	}
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.CoalesceWindow <= 0 {
		opts.CoalesceWindow = 100 * time.Millisecond
	}
	if opts.ReconcileInterval <= 0 {
		opts.ReconcileInterval = time.Minute
	}
	if opts.BackoffInitial <= 0 {
		opts.BackoffInitial = 500 * time.Millisecond
	}
	if opts.BackoffMax < opts.BackoffInitial {
		opts.BackoffMax = max(30*time.Second, opts.BackoffInitial)
	}
	return &Listener{opts: opts}, nil
}

// Run 运行监听循环，直到 ctx 被取消：建立监听连接并处理通知；连接建立失败或中断后指数退避重连。
//
// 连接建立后先全量重载，再处理通知。LISTEN 先于加载生效，因此两者之间发生的变更不会被漏掉；
// 断线期间丢失的通知也由这次全量重载补回。
func (l *Listener) Run(ctx context.Context) error {
	backoff := l.opts.BackoffInitial
	for ctx.Err() == nil {
		conn, err := l.opts.Dial(ctx)
		if err == nil {
			backoff = l.opts.BackoffInitial
			err = l.serve(ctx, conn)
			_ = conn.Close()
		} else if !l.opts.Holder.Ready() && ctx.Err() == nil {
			// 监听不可用时仍要有首个快照，否则 readyz 会一直不可用：降级为按退避节奏轮询加载。
			l.reload(ctx, "监听不可用，降级加载")
		}
		if ctx.Err() != nil {
			return nil
		}
		l.opts.Logger.Warn("监听连接不可用，将退避后重连",
			zap.Error(err), zap.Duration("退避", backoff))
		select {
		case <-ctx.Done():
			return nil
		case <-l.opts.Clock.After(backoff):
		}
		backoff = min(backoff*2, l.opts.BackoffMax)
	}
	return nil
}

// serve 在一条已建立的监听连接上工作：先全量重载，再处理通知。连接中断时返回错误。
func (l *Listener) serve(ctx context.Context, conn Conn) error {
	var (
		retry      <-chan time.Time // 重载失败后的退避重试
		retryDelay = l.opts.BackoffInitial
	)
	// reloadAndTrack 执行重载；失败时安排退避重试，成功时取消重试并重置退避。
	reloadAndTrack := func(reason string) {
		if l.reload(ctx, reason) {
			retry, retryDelay = nil, l.opts.BackoffInitial
			return
		}
		retry = l.opts.Clock.After(retryDelay)
		retryDelay = min(retryDelay*2, l.opts.BackoffMax)
	}
	reloadAndTrack("连接建立后全量重载")

	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 读取协程把通知折叠成一个容量为 1 的信号，天然合并连发的通知。
	signal := make(chan struct{}, 1)
	errCh := make(chan error, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			if _, err := conn.WaitForNotification(rctx); err != nil {
				errCh <- err
				return
			}
			select {
			case signal <- struct{}{}:
			default:
			}
		}
	}()
	defer func() {
		cancel()
		<-readerDone
	}()

	reconcile := l.opts.Clock.After(l.opts.ReconcileInterval)
	var debounce <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		case <-signal:
			if debounce == nil {
				debounce = l.opts.Clock.After(l.opts.CoalesceWindow)
			}
		case <-debounce:
			debounce = nil
			reloadAndTrack("收到变更通知")
		case <-retry:
			retry = nil
			reloadAndTrack("失败后重试")
		case <-reconcile:
			reconcile = l.opts.Clock.After(l.opts.ReconcileInterval)
			reloadAndTrack("周期对账")
		}
	}
}

// reload 全量加载规则并尝试替换快照，返回是否成功。任何失败都只记录告警，当前快照保持不变。
func (l *Listener) reload(ctx context.Context, reason string) bool {
	start := l.opts.Clock.Now()
	version, defs, err := l.opts.Source.Load(ctx)
	if err != nil {
		l.setFailure(failureLoad)
		l.opts.Logger.Warn("规则加载失败，保持当前快照", zap.String("原因", reason), zap.Error(err))
		return false
	}
	if errs := l.opts.Holder.TryReplace(version, defs); len(errs) > 0 {
		l.setFailure(failureBuild)
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		l.opts.Logger.Warn("规则非法，候选快照构建失败，保持当前快照",
			zap.String("原因", reason), zap.Int64("version", version), zap.Strings("错误", msgs))
		return false
	}
	l.setFailure(failureNone)
	// 热更新延迟只作记录，不作性能承诺（信息缺口 I-07）。
	l.opts.Logger.Info("规则快照已更新",
		zap.String("原因", reason), zap.Int64("version", version), zap.Int("规则数", len(defs)),
		zap.Duration("耗时", l.opts.Clock.Now().Sub(start)))
	return true
}
