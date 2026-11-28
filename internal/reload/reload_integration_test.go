//go:build integration

package reload_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/reload"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// 热更新延迟只作记录（信息缺口 I-07），断言只用于发现“秒级以上卡死”。
const hotReloadDeadline = 10 * time.Second

func itCtx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

// gatedDialer 包装真实的监听拨号，可以暂时阻止重连，并统计拨号次数。
type gatedDialer struct {
	s     *store.Store
	gate  atomic.Pointer[chan struct{}]
	dials atomic.Int64
}

func (d *gatedDialer) block() chan struct{} {
	ch := make(chan struct{})
	d.gate.Store(&ch)
	return ch
}

func (d *gatedDialer) Dial(ctx context.Context) (reload.Conn, error) {
	if g := d.gate.Load(); g != nil {
		select {
		case <-*g:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	d.dials.Add(1)
	c, err := d.s.DialNotify(ctx, store.RulesChannel)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// storeSource 把 store.ConfigStore 适配为 reload.Source。reload 不得 import store，适配放在装配处
// （生产代码在 cmd/server，这里是测试里的等价实现）。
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

// instance 是一个运行中的“网关实例”：自己的快照持有者与监听器，共享同一个数据库。
type instance struct {
	holder *snapshot.Holder
	dialer *gatedDialer
	l      *reload.Listener
	logs   *observer.ObservedLogs
}

func startInstance(t *testing.T, s *store.Store) *instance {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	in := &instance{holder: &snapshot.Holder{}, dialer: &gatedDialer{s: s}, logs: logs}
	l, err := reload.New(reload.Options{
		Source:            storeSource{store.NewConfigStore(s)},
		Holder:            in.holder,
		Dial:              in.dialer.Dial,
		Logger:            zap.New(core),
		CoalesceWindow:    20 * time.Millisecond,
		ReconcileInterval: time.Hour, // 对账不应掩盖通知/重连路径的缺陷
		BackoffInitial:    50 * time.Millisecond,
		BackoffMax:        500 * time.Millisecond,
	})
	require.NoError(t, err)
	in.l = l

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run 在取消后未能及时退出")
		}
	})
	return in
}

func (in *instance) waitVersion(t *testing.T, v int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		s := in.holder.Load()
		return s != nil && s.Version == v
	}, hotReloadDeadline, 5*time.Millisecond, "等待快照版本 %d", v)
}

func kw(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindKeyword, Pattern: pattern, Enabled: true}
}

func TestIntegration_写入规则后快照热更新(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)
	in := startInstance(t, s)

	// 空库启动：首个快照版本 0，就绪。
	in.waitVersion(t, 0)
	require.NoError(t, in.l.Ready(itCtx(t)))
	assert.False(t, in.holder.Load().Match("攻击").Hit)

	start := time.Now()
	v, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击")})
	require.NoError(t, err)
	in.waitVersion(t, v)
	t.Logf("热更新延迟（仅记录，不作性能承诺）：%v", time.Since(start))

	assert.True(t, in.holder.Load().Match("一次攻击").Hit)
	assert.Equal(t, []string{"kw-1"}, in.holder.Load().Match("一次攻击").RuleIDs)
}

func TestIntegration_库中出现非法规则时不替换快照(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)
	in := startInstance(t, s)
	v1, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击")})
	require.NoError(t, err)
	in.waitVersion(t, v1)
	before := in.holder.Load()

	// 非法规则无法经 Save 写入；这里绕过仓库直接改库，模拟被篡改或其他版本写入的数据。
	require.NoError(t, s.DB.Exec(`INSERT INTO rules (id, kind, pattern, enabled, version) VALUES ('re-bad', 'regex', '(', true, 2)`).Error)
	require.NoError(t, s.DB.Exec(`UPDATE rules_revision SET version = 2`).Error)
	require.NoError(t, s.DB.Exec(`SELECT pg_notify(?, '{"scope":"rules","version":2}')`, store.RulesChannel).Error)

	require.Eventually(t, func() bool { return in.logs.FilterMessageSnippet("规则非法").Len() > 0 },
		hotReloadDeadline, 5*time.Millisecond)
	assert.Same(t, before, in.holder.Load(), "规则非法时保持旧快照")

	// 修复后（删除非法规则并保存）恢复更新。
	v3, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击"), kw("kw-2", "诈骗")})
	require.NoError(t, err)
	in.waitVersion(t, v3)
	assert.True(t, in.holder.Load().Match("诈骗").Hit)
}

func TestIntegration_数据库不可读时保持旧快照并在恢复后追平(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)
	in := startInstance(t, s)
	v1, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击")})
	require.NoError(t, err)
	in.waitVersion(t, v1)
	before := in.holder.Load()

	// 让规则表暂时不可读，然后触发一次重载。
	require.NoError(t, s.DB.Exec(`ALTER TABLE rules RENAME TO rules_offline`).Error)
	require.NoError(t, s.DB.Exec(`SELECT pg_notify(?, '{"scope":"rules","version":0}')`, store.RulesChannel).Error)
	require.Eventually(t, func() bool { return in.logs.FilterMessageSnippet("加载失败").Len() > 0 },
		hotReloadDeadline, 5*time.Millisecond)
	assert.Same(t, before, in.holder.Load())
	require.NoError(t, in.l.Ready(itCtx(t)), "已有快照时不因后续失败而撤销就绪")

	// 恢复后，退避重试自动追平（此时没有新的通知）。
	require.NoError(t, s.DB.Exec(`ALTER TABLE rules_offline RENAME TO rules`).Error)
	require.NoError(t, s.DB.Exec(`UPDATE rules SET pattern = '洗钱', version = 9`).Error)
	require.NoError(t, s.DB.Exec(`UPDATE rules_revision SET version = 9`).Error)
	in.waitVersion(t, 9)
	assert.True(t, in.holder.Load().Match("洗钱").Hit)
}

func TestIntegration_监听连接被终止后重连并全量重载(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)
	in := startInstance(t, s)
	v1, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击")})
	require.NoError(t, err)
	in.waitVersion(t, v1)
	require.EqualValues(t, 1, in.dialer.dials.Load())

	// 先拦住重连，再终止监听用的后端连接：随后发生的写入，其通知不会送达任何监听者。
	release := in.dialer.block()
	var terminated int
	require.NoError(t, s.DB.Raw(`
		SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND query ILIKE 'listen %'`).Scan(&terminated).Error)
	require.Equal(t, 1, terminated, "应恰好终止一条监听连接")

	v2, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击"), kw("kw-2", "诈骗")})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return in.logs.FilterMessageSnippet("监听连接").Len() > 0 },
		hotReloadDeadline, 5*time.Millisecond, "断线应记录中文告警")
	assert.EqualValues(t, v1, in.holder.Load().Version, "断线期间快照保持旧版本")

	close(release)
	in.waitVersion(t, v2)
	assert.EqualValues(t, 2, in.dialer.dials.Load(), "应当重连过一次")
	assert.True(t, in.holder.Load().Match("诈骗").Hit)

	// 重连后的连接继续正常工作。
	v3, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-3", "洗钱")})
	require.NoError(t, err)
	in.waitVersion(t, v3)
}

func TestIntegration_两个实例共享数据库时同步更新(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	rs := store.NewRuleStore(s)
	a := startInstance(t, s)
	b := startInstance(t, s)
	a.waitVersion(t, 0)
	b.waitVersion(t, 0)

	// 通过一个“实例”的仓库写入（这里共用连接池，等价于任一实例写库），两个实例的快照都会更新。
	v, err := rs.Save(itCtx(t), []rules.Definition{kw("kw-1", "攻击")})
	require.NoError(t, err)
	a.waitVersion(t, v)
	b.waitVersion(t, v)
	assert.True(t, a.holder.Load().Match("攻击").Hit)
	assert.True(t, b.holder.Load().Match("攻击").Hit)
}

func fp(f float64) *float64 { return &f }

func itCategory(code string, priority int) risk.Category {
	return risk.Category{
		Code: code, Name: "名称-" + code, Criteria: "判定标准", Enabled: true, Priority: priority,
		Degrade: risk.DegradeClose, Kind: domain.KindBinary,
		Backfill: &risk.Backfill{
			Trigger:  risk.Trigger{MinProbability: fp(0.8)},
			Target:   risk.Selector{ID: "caller_q1"},
			HighRisk: risk.Value{Probability: fp(1)},
			Safe:     risk.Value{Probability: fp(0)},
		},
	}
}

func (in *instance) hasCategory(code string) bool {
	s := in.holder.Load()
	if s == nil {
		return false
	}
	_, ok := s.Categories().Get(code)
	return ok
}

func TestIntegration_两个实例共享数据库时同步分类变更(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	a := startInstance(t, s)
	b := startInstance(t, s)
	a.waitVersion(t, 0)
	b.waitVersion(t, 0)

	v, err := cs.Create(itCtx(t), itCategory("fraud_risk", 3))
	require.NoError(t, err)
	a.waitVersion(t, v)
	b.waitVersion(t, v)
	assert.True(t, a.hasCategory("fraud_risk"))
	assert.True(t, b.hasCategory("fraud_risk"))

	// 更新与删除同样同步。
	upd := itCategory("fraud_risk", 3)
	upd.Enabled = false
	v, err = cs.Update(itCtx(t), upd)
	require.NoError(t, err)
	a.waitVersion(t, v)
	b.waitVersion(t, v)
	for _, in := range []*instance{a, b} {
		c, ok := in.holder.Load().Categories().Get("fraud_risk")
		require.True(t, ok)
		assert.False(t, c.Enabled)
		assert.Empty(t, in.holder.Load().Categories().Enabled())
	}

	v, err = cs.Delete(itCtx(t), "fraud_risk")
	require.NoError(t, err)
	a.waitVersion(t, v)
	b.waitVersion(t, v)
	assert.False(t, a.hasCategory("fraud_risk"))
	assert.False(t, b.hasCategory("fraud_risk"))
}

func TestIntegration_一次导入使规则分类与问题档案在同一个快照中同时更新(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cfg := store.NewConfigStore(s)
	in := startInstance(t, s)
	in.waitVersion(t, 0)

	sum, err := cfg.Apply(itCtx(t), store.ConfigSet{
		Rules:      []rules.Definition{kw("kw-1", "攻击")},
		Categories: []risk.Category{itCategory("fraud_risk", 3)},
		Profiles: []risk.Profile{{
			Protocol: domain.ProtocolSystemOne, QuestionID: "caller_q1", Kind: domain.KindBinary,
			Safe: risk.Value{Probability: fp(0.02)},
		}},
	}, store.ApplyOptions{})
	require.NoError(t, err)
	in.waitVersion(t, sum.Version)

	// 同一个版本的快照里三者齐备，不存在只更新了一部分的中间状态。
	snap := in.holder.Load()
	assert.True(t, snap.Match("一次攻击").Hit)
	assert.True(t, in.hasCategory("fraud_risk"))
	v, ok := snap.SafeValues().SafeValue(domain.ProtocolSystemOne, domain.Question{ID: "caller_q1", Kind: domain.KindBinary})
	require.True(t, ok)
	assert.InDelta(t, 0.02, v.Probability, 1e-9)

	// 问题档案的单独变更也触发热更新。
	v2, err := store.NewProfileStore(s).Put(itCtx(t), risk.Profile{
		Protocol: domain.ProtocolDecisions, QuestionID: "caller_q9", Kind: domain.KindOrdinal, Safe: risk.Value{Level: func() *int { i := 1; return &i }()},
	})
	require.NoError(t, err)
	in.waitVersion(t, v2)
	_, ok = in.holder.Load().SafeValues().SafeValue(domain.ProtocolDecisions, domain.Question{ID: "caller_q9", Kind: domain.KindOrdinal})
	assert.True(t, ok)
}

func TestIntegration_加载时排除库中的非法分类并告警_其余分类继续生效(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	_, err := cs.Create(itCtx(t), itCategory("good_cat", 1))
	require.NoError(t, err)

	// 绕过仓库写入：模拟校验规则升级后库中已有的非法分类（缺少回填映射），以及 jsonb 无法解析的行。
	require.NoError(t, s.DB.Exec(`
		INSERT INTO categories (code, name, criteria, enabled, priority, degrade, kind, question, overrides, backfill, version)
		VALUES ('legacy_cat', '旧分类', '标准', true, 9, 'close', 'binary', '{}', '{}', 'null', 1),
		       ('broken_cat', '坏分类', '标准', true, 9, 'close', 'binary', '[]', '{}', 'null', 1)`).Error)

	in := startInstance(t, s)
	in.waitVersion(t, 1)

	assert.True(t, in.hasCategory("good_cat"), "其余分类继续生效")
	assert.False(t, in.hasCategory("legacy_cat"), "非法分类不进入快照")
	assert.False(t, in.hasCategory("broken_cat"))
	require.NoError(t, in.l.Ready(itCtx(t)), "分类被排除不影响就绪")
	assert.GreaterOrEqual(t, in.logs.FilterMessageSnippet("分类被排除").Len(), 1)
	assert.GreaterOrEqual(t, in.logs.FilterMessageSnippet("无法解析").Len(), 1)
}
