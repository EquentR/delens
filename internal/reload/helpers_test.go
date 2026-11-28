package reload_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
)

// 测试窗口参数。时钟是假的，所以数值只用于区分不同的定时器。
const (
	testCoalesce  = 100 * time.Millisecond
	testReconcile = 60 * time.Second
	testBackoff0  = 500 * time.Millisecond
	testBackoffMx = 4 * time.Second
)

// ---- 事件日志：记录 dial / load 的先后顺序 ----

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *eventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// ---- 可控时钟 ----

type fakeTimer struct {
	d  time.Duration
	at time.Time
	ch chan time.Time
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{d: d, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	return t.ch
}

// Advance 推进时间并触发所有到期的定时器。
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	rest := c.timers[:0]
	for _, t := range c.timers {
		if !t.at.After(c.now) {
			t.ch <- c.now
		} else {
			rest = append(rest, t)
		}
	}
	c.timers = rest
}

// pending 返回尚未触发、时长为 d 的定时器数量。
func (c *fakeClock) pending(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if t.d == d {
			n++
		}
	}
	return n
}

// waitTimer 等待出现一个时长为 d 的待触发定时器（说明被测代码已经走到那一步）。
func (c *fakeClock) waitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool { return c.pending(d) > 0 }, 5*time.Second, time.Millisecond,
		"等待时长为 %v 的定时器", d)
}

// ---- 可控规则来源 ----

type fakeSource struct {
	log      *eventLog
	mu       sync.Mutex
	version  int64
	input    snapshot.Input
	warnings []string
	err      error
	calls    atomic.Int64
}

func (s *fakeSource) set(version int64, defs ...rules.Definition) {
	s.setConfig(version, snapshot.Input{Rules: defs})
}

// setConfig 设置规则、分类与问题档案；warnings 模拟加载时无法解析而被跳过的配置行。
func (s *fakeSource) setConfig(version int64, in snapshot.Input, warnings ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version, s.input, s.warnings, s.err = version, in, warnings, nil
}

func (s *fakeSource) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakeSource) Load(context.Context) (reload.Loaded, error) {
	s.calls.Add(1)
	if s.log != nil {
		s.log.add("load")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return reload.Loaded{}, s.err
	}
	in := snapshot.Input{
		Rules:      append([]rules.Definition(nil), s.input.Rules...),
		Categories: append([]risk.Category(nil), s.input.Categories...),
		Profiles:   append([]risk.Profile(nil), s.input.Profiles...),
	}
	return reload.Loaded{Version: s.version, Input: in, Warnings: append([]string(nil), s.warnings...)}, nil
}

// ---- 可控监听连接 ----

type fakeConn struct {
	notifyCh chan string
	breakCh  chan error
	closed   atomic.Bool
}

func newFakeConn() *fakeConn {
	return &fakeConn{notifyCh: make(chan string, 64), breakCh: make(chan error, 1)}
}

func (c *fakeConn) notify(payload string) { c.notifyCh <- payload }

// breakWith 模拟连接断开。
func (c *fakeConn) breakWith(err error) { c.breakCh <- err }

func (c *fakeConn) WaitForNotification(ctx context.Context) (string, error) {
	select {
	case p := <-c.notifyCh:
		return p, nil
	case err := <-c.breakCh:
		return "", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *fakeConn) Close() error {
	c.closed.Store(true)
	return nil
}

// ---- 可控拨号器：按顺序返回预置的连接或错误，耗尽后阻塞到 ctx 结束 ----

type dialResult struct {
	conn *fakeConn
	err  error
}

type fakeDialer struct {
	log   *eventLog
	mu    sync.Mutex
	queue []dialResult
	dials atomic.Int64
}

func (d *fakeDialer) pushConn(c *fakeConn) { d.push(dialResult{conn: c}) }
func (d *fakeDialer) pushErr(err error)    { d.push(dialResult{err: err}) }

func (d *fakeDialer) push(r dialResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = append(d.queue, r)
}

func (d *fakeDialer) Dial(ctx context.Context) (reload.Conn, error) {
	d.dials.Add(1)
	if d.log != nil {
		d.log.add("dial")
	}
	d.mu.Lock()
	if len(d.queue) == 0 {
		d.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r := d.queue[0]
	d.queue = d.queue[1:]
	d.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return r.conn, nil
}

// ---- 装配 ----

type harness struct {
	t      *testing.T
	log    *eventLog
	clock  *fakeClock
	source *fakeSource
	dialer *fakeDialer
	holder *snapshot.Holder
	logs   *observer.ObservedLogs
	l      *reload.Listener
	cancel context.CancelFunc
	done   chan error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	log := &eventLog{}
	core, logs := observer.New(zap.DebugLevel)
	h := &harness{
		t:      t,
		log:    log,
		clock:  newFakeClock(),
		source: &fakeSource{log: log},
		dialer: &fakeDialer{log: log},
		holder: &snapshot.Holder{},
		logs:   logs,
	}
	l, err := reload.New(reload.Options{
		Source:            h.source,
		Holder:            h.holder,
		Dial:              h.dialer.Dial,
		Logger:            zap.New(core),
		Clock:             h.clock,
		CoalesceWindow:    testCoalesce,
		ReconcileInterval: testReconcile,
		BackoffInitial:    testBackoff0,
		BackoffMax:        testBackoffMx,
	})
	require.NoError(t, err)
	h.l = l
	return h
}

// start 在后台启动 Run，并在测试结束时停止它。
func (h *harness) start() {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- h.l.Run(ctx) }()
	h.t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(5 * time.Second):
			h.t.Error("Run 在取消后未能及时退出")
		}
	})
}

// waitVersion 等待当前快照的版本变为 v。
func (h *harness) waitVersion(v int64) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		s := h.holder.Load()
		return s != nil && s.Version == v
	}, 5*time.Second, time.Millisecond, "等待快照版本 %d", v)
}

func (h *harness) version() int64 {
	if s := h.holder.Load(); s != nil {
		return s.Version
	}
	return -1
}

func keyword(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindKeyword, Pattern: pattern, Enabled: true}
}

var errBoom = errors.New("boom")
