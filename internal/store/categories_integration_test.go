//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// listenAll 监听配置变更通道，返回读取下一条通知载荷的函数。
func listenAll(t *testing.T, s *store.Store) (next func() store.RuleChange, none func() bool) {
	t.Helper()
	conn, err := s.DialNotify(ctx(t), store.RulesChannel)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	next = func() store.RuleChange {
		wctx, cancel := context.WithTimeout(ctx(t), 5*time.Second)
		defer cancel()
		payload, err := conn.WaitForNotification(wctx)
		require.NoError(t, err, "应收到变更通知")
		var ch store.RuleChange
		require.NoError(t, json.Unmarshal([]byte(payload), &ch))
		return ch
	}
	// none 在短时间内等待：没有任何通知返回 true。
	none = func() bool {
		wctx, cancel := context.WithTimeout(ctx(t), 300*time.Millisecond)
		defer cancel()
		_, err := conn.WaitForNotification(wctx)
		return err != nil
	}
	return next, none
}

func TestCategoryStore_创建后可获取与列出且往返无损(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)

	for i, want := range []risk.Category{sampleBinary(), sampleCategorical(), sampleOrdinal()} {
		v, err := cs.Create(ctx(t), want)
		require.NoError(t, err)
		assert.EqualValues(t, i+1, v, "每次写入递增配置版本")

		got, err := cs.Get(ctx(t), want.Code)
		require.NoError(t, err)
		assert.Equal(t, want, got, want.Code)
	}

	all, err := cs.List(ctx(t))
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"fraud_risk", "severity", "topic_class"}, []string{all[0].Code, all[1].Code, all[2].Code}, "按 code 升序")
}

func TestCategoryStore_写入时拒绝非法分类并返回Report(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	next, none := listenAll(t, s)
	_ = next

	bad := sampleBinary()
	bad.Inject = true
	bad.Criteria = ""
	bad.Degrade = "maybe"
	_, err := cs.Create(ctx(t), bad)
	require.Error(t, err)

	var verr *store.CategoryValidationError
	require.ErrorAs(t, err, &verr)
	require.Len(t, verr.Report.Excluded, 1)
	assert.Equal(t, "fraud_risk", verr.Report.Excluded[0].Key)
	var codes []risk.Code
	for _, is := range verr.Report.Excluded[0].Issues {
		codes = append(codes, is.Code)
	}
	assert.Contains(t, codes, risk.CodeCategoryCriteriaEmpty)
	assert.Contains(t, codes, risk.CodeCategoryDegradeInvalid, "应返回全部问题而不是第一个")

	all, err := cs.List(ctx(t))
	require.NoError(t, err)
	assert.Empty(t, all, "拒绝写入：数据库不变")
	assert.True(t, none(), "被拒绝的写入不得发出通知")

	// 版本也没有变化：随后的合法写入得到版本 1。
	v, err := cs.Create(ctx(t), sampleBinary())
	require.NoError(t, err)
	assert.EqualValues(t, 1, v)
}

func TestCategoryStore_重复创建与更新不存在的分类(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	_, none := listenAll(t, s)

	_, err := cs.Create(ctx(t), sampleBinary())
	require.NoError(t, err)

	_, err = cs.Create(ctx(t), sampleBinary())
	assert.ErrorIs(t, err, store.ErrCategoryExists)

	missing := sampleCategorical()
	_, err = cs.Update(ctx(t), missing)
	assert.ErrorIs(t, err, store.ErrCategoryNotFound)

	_, err = cs.Get(ctx(t), "no_such")
	assert.ErrorIs(t, err, store.ErrCategoryNotFound)
	_, err = cs.Delete(ctx(t), "no_such")
	assert.ErrorIs(t, err, store.ErrCategoryNotFound)

	// 失败的写入不留下版本空洞：此时配置版本仍是 1。
	var version int64
	require.NoError(t, s.DB.Raw(`SELECT version FROM rules_revision`).Scan(&version).Error)
	assert.EqualValues(t, 1, version)
	_ = none
}

func TestCategoryStore_更新与删除(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	_, err := cs.Create(ctx(t), sampleBinary())
	require.NoError(t, err)

	upd := sampleBinary()
	upd.Name = "改名后的欺诈风险"
	upd.Enabled = false
	upd.Priority = 99
	v, err := cs.Update(ctx(t), upd)
	require.NoError(t, err)
	assert.EqualValues(t, 2, v)
	got, err := cs.Get(ctx(t), "fraud_risk")
	require.NoError(t, err)
	assert.Equal(t, upd, got)

	// 更新为非法内容被拒绝，旧内容保留。
	bad := upd
	bad.Inject = true
	bad.Criteria = ""
	_, err = cs.Update(ctx(t), bad)
	var verr *store.CategoryValidationError
	require.ErrorAs(t, err, &verr)
	got, err = cs.Get(ctx(t), "fraud_risk")
	require.NoError(t, err)
	assert.Equal(t, upd, got)

	v, err = cs.Delete(ctx(t), "fraud_risk")
	require.NoError(t, err)
	assert.EqualValues(t, 3, v)
	_, err = cs.Get(ctx(t), "fraud_risk")
	assert.ErrorIs(t, err, store.ErrCategoryNotFound)
}

func TestCategoryStore_行记录版本与更新时间(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	_, err := cs.Create(ctx(t), sampleBinary())
	require.NoError(t, err)
	v2, err := cs.Create(ctx(t), sampleCategorical())
	require.NoError(t, err)

	var rowVersion int64
	var updated time.Time
	require.NoError(t, s.DB.Raw(`SELECT version, updated_at FROM categories WHERE code = 'topic_class'`).Row().Scan(&rowVersion, &updated))
	assert.Equal(t, v2, rowVersion)
	assert.WithinDuration(t, time.Now(), updated, time.Minute)
}

func TestCategoryStore_写入在同一事务内发出通知且载荷不含内容(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	next, _ := listenAll(t, s)

	const sentinelCriteria = "SENTINEL-RAW-7f3a"

	c := sampleBinary()
	c.Criteria = sentinelCriteria
	v, err := cs.Create(ctx(t), c)
	require.NoError(t, err)
	ch := next()
	assert.Equal(t, "categories", ch.Scope)
	assert.Equal(t, v, ch.Version)
	// 通知载荷只含范围与版本号，不得包含分类内容（如敏感 Criteria 值）。
	raw, _ := json.Marshal(ch)
	assert.NotContains(t, string(raw), sentinelCriteria, "通知载荷不得包含分类原文内容")

	v, err = cs.Update(ctx(t), c)
	require.NoError(t, err)
	updateCh := next()
	assert.Equal(t, v, updateCh.Version)
	raw, _ = json.Marshal(updateCh)
	assert.NotContains(t, string(raw), sentinelCriteria, "更新通知载荷不得包含分类原文内容")

	v, err = cs.Delete(ctx(t), c.Code)
	require.NoError(t, err)
	assert.Equal(t, v, next().Version)
}

func TestProfileStore_写入列出获取删除(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	ps := store.NewProfileStore(s)
	next, none := listenAll(t, s)

	want := sampleProfile()
	v, err := ps.Put(ctx(t), want)
	require.NoError(t, err)
	assert.EqualValues(t, 1, v)
	ch := next()
	assert.Equal(t, "profiles", ch.Scope)
	assert.Equal(t, v, ch.Version)

	got, err := ps.Get(ctx(t), want.Protocol, want.QuestionID, want.Kind)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	// 同一匹配键再次写入是更新，不新增行。
	want.Safe = risk.Value{Probability: fp(0.5)}
	_, err = ps.Put(ctx(t), want)
	require.NoError(t, err)
	_ = next()
	_, err = ps.Put(ctx(t), sampleProfileOrdinal())
	require.NoError(t, err)
	_ = next()
	all, err := ps.List(ctx(t))
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, sampleProfileOrdinal(), all[0], "按协议、题号、类型升序：decisions 在 systemone 之前")
	assert.Equal(t, want, all[1])

	// 非法档案被拒绝：返回 Report，不写入不通知。
	bad := sampleProfile()
	bad.QuestionID = "caller_q9"
	bad.Safe = risk.Value{Probability: fp(7)}
	_, err = ps.Put(ctx(t), bad)
	var verr *store.ProfileValidationError
	require.ErrorAs(t, err, &verr)
	require.Len(t, verr.Report.Excluded, 1)
	assert.Equal(t, risk.CodeProfileSafeValueOutOfRange, verr.Report.Excluded[0].Issues[0].Code)
	assert.True(t, none())

	_, err = ps.Delete(ctx(t), want.Protocol, want.QuestionID, want.Kind)
	require.NoError(t, err)
	_ = next()
	_, err = ps.Get(ctx(t), want.Protocol, want.QuestionID, want.Kind)
	assert.ErrorIs(t, err, store.ErrProfileNotFound)
	_, err = ps.Delete(ctx(t), domain.ProtocolSystemOne, "nope", domain.KindBinary)
	assert.ErrorIs(t, err, store.ErrProfileNotFound)
}

func TestConfigStore_Load返回库中全部配置并跳过无法解析的行(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cs := store.NewCategoryStore(s)
	_, err := cs.Create(ctx(t), sampleBinary())
	require.NoError(t, err)

	// 绕过仓库写入：一条按当前规则非法但可解析的分类，一条 jsonb 形状错误的分类。
	require.NoError(t, s.DB.Exec(`
		INSERT INTO categories (code, name, criteria, enabled, priority, degrade, kind, question, overrides, backfill, version)
		VALUES ('legacy_cat', '旧分类', '标准', true, 0, 'close', 'binary', '{}', '{}', 'null', 1),
		       ('broken_cat', '坏分类', '标准', true, 0, 'close', 'binary', '[]', '{}', 'null', 1)`).Error)

	cfg := store.NewConfigStore(s)
	st, err := cfg.Load(ctx(t))
	require.NoError(t, err)

	var codes []string
	for _, c := range st.Config.Categories {
		codes = append(codes, c.Code)
	}
	assert.Equal(t, []string{"fraud_risk", "legacy_cat"}, codes, "可解析的行原样返回，是否合法交给快照构建判断")
	require.Len(t, st.Warnings, 1)
	assert.Contains(t, st.Warnings[0], "broken_cat")

	// 导出是严格的：库中存在无法解析的行时拒绝导出，避免悄悄生成缺项的备份。
	_, err = cfg.Export(ctx(t))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken_cat")
}
