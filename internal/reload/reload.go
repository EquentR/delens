// Package reload 负责配置快照的热更新：监听数据库通知，全量重载规则、自定义分类与问题档案，
// 构建候选快照并原子替换。
//
// 失败（数据库不可读、规则非法、构建失败）只记录告警并保持当前快照；库中已有的非法分类/问题档案
// 被排除出快照并告警，其余配置继续生效（规格 §4.1）。
// 监听连接断开后指数退避重连，重连成功后全量重载（NOTIFY 在断线期间不保证送达）。
package reload

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/snapshot"
)

// Loaded 是一次全量加载的结果：同一读视图下的配置版本与全部规则、分类、问题档案。
type Loaded struct {
	Version int64
	Input   snapshot.Input
	// Warnings 是加载阶段已经跳过的配置行（例如 jsonb 无法解析的分类），每条都是不含原文的中文说明。
	Warnings []string
}

// Source 是配置来源。Load 必须在一致的读视图中返回配置版本与全部配置，不得返回半新半旧的内容。
type Source interface {
	Load(ctx context.Context) (Loaded, error)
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

	// AfterReload 是可选钩子：每次快照成功更新后被调用（在同一 goroutine 中同步执行）。
	// 用于让依赖同一通知通道的配置（例如上游端点）跟随刷新。钩子出错只记录日志，不影响快照。
	AfterReload func(ctx context.Context)
}

// failure 是最近一次重载失败的粗粒度类别，供就绪检查说明原因。
type failure int

const (
	failureNone     failure = iota // 尚无失败记录
	failureLoad                    // 数据库不可读
	failureBuild                   // 规则非法，候选快照构建失败
	reasonReconcile = "周期对账"
)

// Listener 监听规则变更并维护快照。
type Listener struct {
	opts Options

	mu   sync.Mutex
	last failure
}

// NotReadyError 表示尚无可用的配置快照。ReadyReason 只含粗粒度的中文原因，
// 不含底层错误细节，可以安全地展示在就绪检查的响应中。
type NotReadyError struct {
	reason string
}

func (e *NotReadyError) Error() string { return "配置快照未就绪：" + e.reason }

// ReadyReason 返回可对外展示的未就绪原因。
func (e *NotReadyError) ReadyReason() string { return e.reason }

// Ready 是就绪检查：尚无可用的配置快照时返回 *NotReadyError。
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
		return &NotReadyError{reason: "无法读取规则与分类，尚无可用的配置快照（详见服务日志）"}
	case failureBuild:
		return &NotReadyError{reason: "规则非法，无法构建配置快照（详见服务日志）"}
	default:
		return &NotReadyError{reason: "尚未加载配置快照"}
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
			reloadAndTrack(reasonReconcile)
		}
	}
}

// reload 全量加载配置并尝试替换快照，返回是否成功。任何失败都只记录告警，当前快照保持不变。
// 被排除的非法分类/问题档案不算失败：它们被告警，其余配置照常生效。
func (l *Listener) reload(ctx context.Context, reason string) bool {
	start := l.opts.Clock.Now()
	prev := l.opts.Holder.Load()
	loaded, err := l.opts.Source.Load(ctx)
	if err != nil {
		l.setFailure(failureLoad)
		l.opts.Logger.Warn("规则与分类加载失败，保持当前快照", zap.String("原因", reason), zap.Error(err))
		return false
	}
	version := loaded.Version
	// 加载阶段的跳过告警（如数据库行 jsonb 无法解析）一并并入快照，
	// 让管理界面能看到全部"已保存但未生效"的配置，而非只有构建阶段排除项。
	res := l.opts.Holder.TryReplace(version, loaded.Input, loaded.Warnings...)
	if res.Failed() {
		l.setFailure(failureBuild)
		msgs := make([]string, 0, len(res.RuleErrors))
		for _, e := range res.RuleErrors {
			msgs = append(msgs, e.Error())
		}
		l.opts.Logger.Warn("规则非法，候选快照构建失败，保持当前快照",
			zap.String("原因", reason), zap.Int64("version", version), zap.Strings("错误", msgs))
		return false
	}
	l.setFailure(failureNone)
	// 周期性对账且版本未变化时不输出常规刷新日志，避免周期刷屏；版本有变化或失败时照常记录。
	if reason != reasonReconcile || prev == nil || prev.Version != version {
		for _, w := range loaded.Warnings {
			l.opts.Logger.Warn("配置行无法解析，已跳过", zap.Int64("version", version), zap.String("说明", w))
		}
		for _, ex := range res.Categories.Excluded {
			l.opts.Logger.Warn("分类被排除，未进入快照", zap.Int64("version", version),
				zap.String("分类", ex.Key), zap.Strings("问题", issueStrings(ex.Issues)))
		}
		for _, ex := range res.Profiles.Excluded {
			l.opts.Logger.Warn("问题档案被排除，未进入快照", zap.Int64("version", version),
				zap.String("档案", ex.Key), zap.Strings("问题", issueStrings(ex.Issues)))
		}
		// 热更新延迟只作记录，不作性能承诺（信息缺口 I-07）。
		l.opts.Logger.Info("配置快照已更新",
			zap.String("原因", reason), zap.Int64("version", version),
			zap.Int("规则数", len(loaded.Input.Rules)),
			zap.Int("分类数", len(loaded.Input.Categories)-len(res.Categories.Excluded)),
			zap.Int("问题档案数", len(loaded.Input.Profiles)-len(res.Profiles.Excluded)),
			zap.Duration("耗时", l.opts.Clock.Now().Sub(start)))
	}
	if l.opts.AfterReload != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					l.opts.Logger.Warn("重载后钩子执行失败", zap.String("类型", fmt.Sprintf("%T", r)))
				}
			}()
			l.opts.AfterReload(ctx)
		}()
	}
	return true
}

func issueStrings[T fmt.Stringer](issues []T) []string {
	out := make([]string, 0, len(issues))
	for _, is := range issues {
		out = append(out, is.String())
	}
	return out
}
