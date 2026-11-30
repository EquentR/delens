package reload_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
)

func TestRun_启动时先建立监听再全量加载并构建首个快照(t *testing.T) {
	h := newHarness(t)
	h.source.set(7, keyword("kw-1", "攻击"))
	h.dialer.pushConn(newFakeConn())

	h.start()
	h.waitVersion(7)

	snap := h.holder.Load()
	require.NotNil(t, snap)
	assert.True(t, snap.Match("这是一次攻击").Hit)
	// 必须先 LISTEN 再加载：否则两者之间发生的变更既不在加载结果里，也收不到通知。
	assert.Equal(t, []string{"dial", "load"}, h.log.snapshot())
}

func TestRun_收到通知后在合并窗口结束时重载且突发通知只重载一次(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	conn := newFakeConn()
	h.dialer.pushConn(conn)
	h.start()
	h.waitVersion(1)
	require.EqualValues(t, 1, h.source.calls.Load())

	// 规则变更并连发三条通知（载荷只含范围与版本，监听器不依赖其内容）。
	h.source.set(2, keyword("kw-1", "攻击"), keyword("kw-2", "诈骗"))
	conn.notify(`{"scope":"rules","version":2}`)
	conn.notify(`{"scope":"rules","version":2}`)
	conn.notify(`{"scope":"rules","version":2}`)
	h.clock.waitTimer(t, testCoalesce)

	// 窗口未结束，不应重载。
	assert.EqualValues(t, 1, h.source.calls.Load())
	assert.EqualValues(t, 1, h.version())

	h.clock.Advance(testCoalesce)
	h.waitVersion(2)
	assert.True(t, h.holder.Load().Match("诈骗").Hit)

	// 合并：三条通知只触发一次重载（加上启动时的那一次）。
	assert.EqualValues(t, 2, h.source.calls.Load())
}

// 触发一次由通知驱动的重载，并等待它完成（以 Load 调用次数为准）。
func (h *harness) notifyAndReload(conn *fakeConn) {
	h.t.Helper()
	before := h.source.calls.Load()
	conn.notify(`{"scope":"rules","version":0}`)
	h.clock.waitTimer(h.t, testCoalesce)
	h.clock.Advance(testCoalesce)
	require.Eventually(h.t, func() bool { return h.source.calls.Load() > before }, 5*time.Second, time.Millisecond)
}

func TestRun_数据库不可读时保持当前快照并记录中文告警(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	conn := newFakeConn()
	h.dialer.pushConn(conn)
	h.start()
	h.waitVersion(1)
	before := h.holder.Load()

	h.source.fail(errBoom)
	h.notifyAndReload(conn)

	require.Eventually(t, func() bool {
		return h.logs.FilterMessageSnippet("加载失败").Len() > 0
	}, 5*time.Second, time.Millisecond)
	assert.Same(t, before, h.holder.Load(), "加载失败不得替换当前快照")
	assert.True(t, h.holder.Load().Match("攻击").Hit)
}

func TestRun_规则非法时构建失败并保持当前快照(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	conn := newFakeConn()
	h.dialer.pushConn(conn)
	h.start()
	h.waitVersion(1)
	before := h.holder.Load()

	// 绕过 Save 的校验直接写库、或被篡改的数据：其中一条规则非法，整套候选都不得生效。
	h.source.set(2, keyword("kw-2", "诈骗"), rules.Definition{ID: "re-bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true})
	h.notifyAndReload(conn)

	require.Eventually(t, func() bool {
		return h.logs.FilterMessageSnippet("规则非法").Len() > 0
	}, 5*time.Second, time.Millisecond)
	assert.Same(t, before, h.holder.Load(), "不会出现半新半旧的快照")
	assert.False(t, h.holder.Load().Match("诈骗").Hit)
	assert.True(t, h.holder.Load().Match("攻击").Hit)
}

func TestRun_连接断开后指数退避重连并在重连成功后全量重载(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	conn1 := newFakeConn()
	h.dialer.pushConn(conn1)
	h.start()
	h.waitVersion(1)

	// 断线期间规则被修改，通知丢失（没有任何连接在监听）。
	h.source.set(2, keyword("kw-1", "攻击"), keyword("kw-2", "诈骗"))
	conn1.breakWith(errBoom)
	h.clock.waitTimer(t, testBackoff0)
	assert.EqualValues(t, 1, h.version(), "断线期间快照保持不变")
	assert.Eventually(t, conn1.closed.Load, 5*time.Second, time.Millisecond, "断开的连接应被关闭")

	// 重连：前两次失败，退避时间指数增长；第三次成功。
	conn2 := newFakeConn()
	h.dialer.pushErr(errBoom)
	h.dialer.pushErr(errBoom)
	h.dialer.pushConn(conn2)

	h.clock.Advance(testBackoff0)
	h.clock.waitTimer(t, 2*testBackoff0)
	h.clock.Advance(2 * testBackoff0)
	h.clock.waitTimer(t, 4*testBackoff0)
	h.clock.Advance(4 * testBackoff0)

	// 重连成功后全量重载，补回断线期间丢失的变更。
	h.waitVersion(2)
	assert.EqualValues(t, 4, h.dialer.dials.Load())
	assert.True(t, h.holder.Load().Match("诈骗").Hit)
	assert.GreaterOrEqual(t, h.logs.FilterMessageSnippet("监听连接").Len(), 1, "应记录中文告警")

	// 新连接可以继续收到通知。
	h.source.set(3, keyword("kw-3", "洗钱"))
	conn2.notify(`{"scope":"rules","version":3}`)
	h.clock.waitTimer(t, testCoalesce)
	h.clock.Advance(testCoalesce)
	h.waitVersion(3)
}

func TestRun_重连成功后退避重新从初始值开始(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	conn1, conn2 := newFakeConn(), newFakeConn()
	h.dialer.pushConn(conn1)
	h.dialer.pushErr(errBoom)
	h.dialer.pushConn(conn2)
	h.start()
	h.waitVersion(1)

	conn1.breakWith(errBoom)
	h.clock.waitTimer(t, testBackoff0)
	h.clock.Advance(testBackoff0) // 拨号失败
	h.clock.waitTimer(t, 2*testBackoff0)
	h.clock.Advance(2 * testBackoff0) // 拨号成功
	require.Eventually(t, func() bool { return h.dialer.dials.Load() == 3 }, 5*time.Second, time.Millisecond)

	// 第二次断线：退避应回到初始值，而不是延续上一轮的 4*初始值。
	conn2.breakWith(errBoom)
	h.clock.waitTimer(t, testBackoff0)
}

func TestRun_监听不可用时仍按退避节奏全量加载以降级为轮询(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	h.dialer.pushErr(errBoom)
	h.start()

	// 没有任何监听连接也应当构建出首个快照，避免 readyz 一直不可用。
	h.waitVersion(1)
	h.clock.waitTimer(t, testBackoff0)
}

func TestRun_周期对账重载补回丢失的通知(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	h.dialer.pushConn(newFakeConn())
	h.start()
	h.waitVersion(1)
	h.clock.waitTimer(t, testReconcile)

	// 规则变更了，但通知丢失；没有通知时快照保持不变。
	h.source.set(2, keyword("kw-2", "诈骗"))
	h.clock.Advance(testReconcile - time.Second)
	assert.EqualValues(t, 1, h.version())

	h.clock.Advance(time.Second)
	h.waitVersion(2)

	// 对账是周期性的：下一轮定时器被重新装上。
	h.source.set(3, keyword("kw-3", "洗钱"))
	h.clock.waitTimer(t, testReconcile)
	h.clock.Advance(testReconcile)
	h.waitVersion(3)
}

func TestRun_周期对账版本未变化时不输出常规刷新日志(t *testing.T) {
	h := newHarness(t)
	h.source.set(1, keyword("kw-1", "攻击"))
	h.dialer.pushConn(newFakeConn())
	h.start()
	h.waitVersion(1)
	h.clock.waitTimer(t, testReconcile)

	// 启动时的全量重载应有 1 条日志。
	require.Equal(t, 1, h.logs.FilterMessage("配置快照已更新").Len())
	beforeCalls := h.source.calls.Load()

	// 推进一个对账周期但版本未变：应完成加载但不新增“配置快照已更新”日志。
	h.clock.Advance(testReconcile)
	require.Eventually(t, func() bool { return h.source.calls.Load() > beforeCalls }, 5*time.Second, time.Millisecond)
	h.clock.waitTimer(t, testReconcile)
	assert.Equal(t, 1, h.logs.FilterMessage("配置快照已更新").Len())

	// 若对账期间配置版本实际发生变化，仍应记录更新日志。
	h.source.set(2, keyword("kw-2", "诈骗"))
	h.clock.Advance(testReconcile)
	h.waitVersion(2)
	assert.Equal(t, 2, h.logs.FilterMessage("配置快照已更新").Len())
}

func TestRun_重载失败后按退避重试直到成功且无首个快照时保持未就绪(t *testing.T) {
	h := newHarness(t)
	h.source.fail(errBoom)
	h.dialer.pushConn(newFakeConn())
	h.start()

	// 首次加载失败：没有快照。
	h.clock.waitTimer(t, testBackoff0)
	assert.False(t, h.holder.Ready())

	// 第二次仍失败：退避翻倍。
	h.clock.Advance(testBackoff0)
	h.clock.waitTimer(t, 2*testBackoff0)
	assert.False(t, h.holder.Ready())

	// 数据库恢复后的下一次重试成功，并且不再有重试定时器。
	h.source.set(5, keyword("kw-1", "攻击"))
	h.clock.Advance(2 * testBackoff0)
	h.waitVersion(5)
	assert.Zero(t, h.clock.pending(testBackoff0)+h.clock.pending(2*testBackoff0)+h.clock.pending(4*testBackoff0))
}

func TestReady_无首个快照时未就绪并说明原因_有快照后保持就绪(t *testing.T) {
	h := newHarness(t)

	// 尚未运行：未就绪。
	err := h.l.Ready(context.Background())
	require.Error(t, err)
	var nr *reload.NotReadyError
	require.ErrorAs(t, err, &nr)
	assert.Contains(t, nr.ReadyReason(), "尚未加载")

	// 数据库不可读：原因说明读取失败，且不泄漏底层错误细节。
	h.source.fail(errors.New("dial tcp 10.0.0.9:5432: SENTINEL-RAW-7f3a"))
	conn := newFakeConn()
	h.dialer.pushConn(conn)
	h.start()
	h.clock.waitTimer(t, testBackoff0)
	err = h.l.Ready(context.Background())
	require.ErrorAs(t, err, &nr)
	assert.Contains(t, nr.ReadyReason(), "无法读取规则")
	assert.NotContains(t, nr.ReadyReason(), "SENTINEL-RAW-7f3a")

	// 规则非法：原因说明构建失败。
	h.source.set(1, rules.Definition{ID: "re-bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true})
	h.clock.Advance(testBackoff0)
	h.clock.waitTimer(t, 2*testBackoff0)
	err = h.l.Ready(context.Background())
	require.ErrorAs(t, err, &nr)
	assert.Contains(t, nr.ReadyReason(), "规则非法")

	// 首个快照构建成功后就绪；之后的失败不会撤销就绪（继续使用旧快照）。
	h.source.set(2, keyword("kw-1", "攻击"))
	h.clock.Advance(2 * testBackoff0)
	h.waitVersion(2)
	require.NoError(t, h.l.Ready(context.Background()))

	h.source.fail(errBoom)
	h.notifyAndReload(conn)
	assert.NoError(t, h.l.Ready(context.Background()))
}

func okCategory(code string) risk.Category {
	p := func(f float64) *float64 { return &f }
	return risk.Category{
		Code: code, Name: "名称", Criteria: "判定标准", Enabled: true, Priority: 1,
		Degrade: risk.DegradeClose, Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: p(0.8)},
			Target:   risk.Selector{ID: "caller_q1"},
			HighRisk: risk.Value{Probability: p(1)},
			Safe:     risk.Value{Probability: p(0)},
		},
	}
}

func TestRun_分类与问题档案随规则一同进入快照(t *testing.T) {
	h := newHarness(t)
	p := 0.1
	h.source.setConfig(4, snapshot.Input{
		Rules:      []rules.Definition{keyword("kw-1", "攻击")},
		Categories: []risk.Category{okCategory("fraud_risk")},
		Profiles:   []risk.Profile{{Protocol: domain.ProtocolSystemOne, QuestionID: "q1", Kind: domain.KindBinary, Safe: risk.Value{Probability: &p}}},
	})
	h.dialer.pushConn(newFakeConn())
	h.start()
	h.waitVersion(4)

	snap := h.holder.Load()
	_, ok := snap.Categories().Get("fraud_risk")
	assert.True(t, ok)
	_, ok = snap.SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "q1", Kind: domain.KindBinary})
	assert.True(t, ok)
	assert.True(t, snap.Match("攻击").Hit)
}

func TestRun_库中非法分类被排除并告警_其余配置继续生效(t *testing.T) {
	h := newHarness(t)
	bad := okCategory("bad_cat")
	bad.Inject = true
	bad.Criteria = ""
	h.source.setConfig(2, snapshot.Input{
		Rules:      []rules.Definition{keyword("kw-1", "攻击")},
		Categories: []risk.Category{okCategory("good_cat"), bad},
	}, `分类 "broken_row" 的 jsonb 无法解析`)
	h.dialer.pushConn(newFakeConn())
	h.start()
	h.waitVersion(2)

	snap := h.holder.Load()
	_, ok := snap.Categories().Get("good_cat")
	assert.True(t, ok)
	_, ok = snap.Categories().Get("bad_cat")
	assert.False(t, ok, "非法分类不进入快照")

	// 排除与加载时跳过的配置行都要有中文告警，并带上分类 code 与问题码。
	require.Eventually(t, func() bool { return h.logs.FilterMessageSnippet("分类被排除").Len() > 0 }, 5*time.Second, time.Millisecond)
	entry := h.logs.FilterMessageSnippet("分类被排除").All()[0]
	assert.Equal(t, "bad_cat", entry.ContextMap()["分类"])
	assert.Contains(t, fmt.Sprint(entry.ContextMap()["问题"]), string(risk.CodeCategoryCriteriaEmpty))
	assert.GreaterOrEqual(t, h.logs.FilterMessageSnippet("无法解析").Len(), 1)
}

func TestRun_规则非法时分类变更也不生效(t *testing.T) {
	h := newHarness(t)
	conn := newFakeConn()
	h.dialer.pushConn(conn)
	h.source.setConfig(1, snapshot.Input{Categories: []risk.Category{okCategory("old_cat")}})
	h.start()
	h.waitVersion(1)
	before := h.holder.Load()

	h.source.setConfig(2, snapshot.Input{
		Rules:      []rules.Definition{{ID: "re-bad", Kind: rules.KindRegex, Pattern: "(", Enabled: true}},
		Categories: []risk.Category{okCategory("new_cat")},
	})
	h.notifyAndReload(conn)
	require.Eventually(t, func() bool { return h.logs.FilterMessageSnippet("规则非法").Len() > 0 }, 5*time.Second, time.Millisecond)

	assert.Same(t, before, h.holder.Load())
	_, ok := h.holder.Load().Categories().Get("new_cat")
	assert.False(t, ok)
}
