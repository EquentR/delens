//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

func tableExists(t *testing.T, s *store.Store, name string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, s.DB.Raw(
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?)`, name,
	).Scan(&exists).Error)
	return exists
}

var baselineTables = []string{"audit_events", "oidc_config", "users", "sessions"}

func TestMigrate_Up创建基线表且幂等(t *testing.T) {
	s := storetest.NewStore(t)

	require.NoError(t, store.MigrateUp(ctx(t), s))
	for _, name := range baselineTables {
		assert.True(t, tableExists(t, s, name), name)
	}

	// 再次执行不报错，也不重复变更。
	require.NoError(t, store.MigrateUp(ctx(t), s))

	st, err := store.MigrateStatus(ctx(t), s)
	require.NoError(t, err)
	require.NotEmpty(t, st)
	for _, m := range st {
		assert.True(t, m.Applied, "迁移 %d 应已应用", m.Version)
	}
}

func TestMigrate_Down可逆回到空库(t *testing.T) {
	s := storetest.NewStore(t)
	require.NoError(t, store.MigrateUp(ctx(t), s))

	require.NoError(t, store.MigrateDownAll(ctx(t), s))
	for _, name := range baselineTables {
		assert.False(t, tableExists(t, s, name), name)
	}

	// 回滚后可以重新升级。
	require.NoError(t, store.MigrateUp(ctx(t), s))
	assert.True(t, tableExists(t, s, "audit_events"))
}

func TestMigrate_Down一步只回滚最近一次迁移(t *testing.T) {
	s := storetest.NewStore(t)
	require.NoError(t, store.MigrateUp(ctx(t), s))

	before, err := store.MigrateStatus(ctx(t), s)
	require.NoError(t, err)
	require.NoError(t, store.MigrateDown(ctx(t), s))
	after, err := store.MigrateStatus(ctx(t), s)
	require.NoError(t, err)

	appliedBefore, appliedAfter := 0, 0
	for _, m := range before {
		if m.Applied {
			appliedBefore++
		}
	}
	for _, m := range after {
		if m.Applied {
			appliedAfter++
		}
	}
	assert.Equal(t, appliedBefore-1, appliedAfter)
}

func TestAuditEvents_是仅含default分区的分区父表(t *testing.T) {
	s := storetest.NewMigratedStore(t)

	var partitioned bool
	require.NoError(t, s.DB.Raw(
		`SELECT EXISTS (SELECT 1 FROM pg_partitioned_table WHERE partrelid = 'audit_events'::regclass)`,
	).Scan(&partitioned).Error)
	assert.True(t, partitioned)

	var parts []string
	require.NoError(t, s.DB.Raw(
		`SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'audit_events'::regclass ORDER BY 1`,
	).Scan(&parts).Error)
	assert.Equal(t, []string{"audit_events_default"}, parts, "分区策略待研究，阶段一只创建 default 分区")

	// 主键包含 created_at（分区键）。
	var pkCols []string
	require.NoError(t, s.DB.Raw(`
		SELECT a.attname FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = 'audit_events'::regclass AND i.indisprimary ORDER BY 1`).Scan(&pkCols).Error)
	assert.Equal(t, []string{"created_at", "id"}, pkCols)
}

func TestAuditEvents_写入与约束(t *testing.T) {
	s := storetest.NewMigratedStore(t)

	insert := func(route, tier string) error {
		return s.DB.Exec(`INSERT INTO audit_events (trace_id, protocol, route_state, retention_tier) VALUES ('t-1', 'system_one', ?, ?)`, route, tier).Error
	}
	require.NoError(t, insert("HIT_UPSTREAM", "long"))
	for _, rs := range []string{"MISS_SAMPLED_UPSTREAM", "MISS_BYPASS", "MISS_FORWARD", "UPSTREAM_FALLBACK"} {
		require.NoError(t, insert(rs, "short"), rs)
	}
	assert.Error(t, insert("NOT_A_STATE", "long"))
	assert.Error(t, insert("HIT_UPSTREAM", "weird"))

	var n int64
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM audit_events_default`).Scan(&n).Error)
	assert.EqualValues(t, 5, n)

	// question_results 必须是 JSON 数组。
	err := s.DB.Exec(`INSERT INTO audit_events (trace_id, protocol, route_state, retention_tier, question_results) VALUES ('t-2','system_one','HIT_UPSTREAM','long','{"a":1}')`).Error
	assert.Error(t, err)
}

func TestAuditEvents_真实表结构通过schema_lint(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	cols, err := store.ListColumns(ctx(t), s, "audit_events")
	require.NoError(t, err)
	require.NotEmpty(t, cols)
	assert.Empty(t, store.LintAuditColumns(cols), "audit_events 不得存在可保存原文或完整上游响应的列（G4）")
}

func TestOIDCConfig_单行约束与初始状态(t *testing.T) {
	s := storetest.NewMigratedStore(t)

	var state string
	var epoch int64
	row := s.DB.Raw(`SELECT state, config_epoch FROM oidc_config`).Row()
	require.NoError(t, row.Scan(&state, &epoch))
	assert.Equal(t, "unconfigured", state)
	assert.EqualValues(t, 0, epoch)

	var n int64
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM oidc_config`).Scan(&n).Error)
	assert.EqualValues(t, 1, n)

	// 单行约束与状态 CHECK：主键冲突、singleton 非 true、非法状态值均被拒绝。
	assert.Error(t, s.DB.Exec(`INSERT INTO oidc_config (singleton, state) VALUES (true, 'unconfigured')`).Error, "单行约束：主键冲突")
	assert.Error(t, s.DB.Exec(`INSERT INTO oidc_config (singleton, state) VALUES (false, 'unconfigured')`).Error, "singleton 只能为 true")
	assert.Error(t, s.DB.Exec(`UPDATE oidc_config SET state = 'bogus'`).Error)
}

func TestUsersAndSessions(t *testing.T) {
	s := storetest.NewMigratedStore(t)

	require.NoError(t, s.DB.Exec(`INSERT INTO users (issuer, subject, is_admin, status) VALUES ('https://idp', 'sub-1', true, 'active')`).Error)
	assert.Error(t, s.DB.Exec(`INSERT INTO users (issuer, subject, is_admin, status) VALUES ('https://idp', 'sub-1', false, 'pending')`).Error, "issuer+subject 唯一")
	assert.Error(t, s.DB.Exec(`INSERT INTO users (issuer, subject, status) VALUES ('https://idp', 'sub-2', 'bogus')`).Error)

	var uid int64
	require.NoError(t, s.DB.Raw(`SELECT id FROM users WHERE subject = 'sub-1'`).Scan(&uid).Error)

	require.NoError(t, s.DB.Exec(
		`INSERT INTO sessions (token_hash, user_id, config_epoch, expires_at) VALUES ('\x01', ?, 0, now() + interval '1 hour')`, uid).Error)
	assert.Error(t, s.DB.Exec(
		`INSERT INTO sessions (token_hash, user_id, config_epoch, expires_at) VALUES ('\x01', ?, 0, now() + interval '1 hour')`, uid).Error, "令牌哈希唯一")

	require.NoError(t, s.DB.Exec(`DELETE FROM users WHERE id = ?`, uid).Error)
	var n int64
	require.NoError(t, s.DB.Raw(`SELECT count(*) FROM sessions`).Scan(&n).Error)
	assert.EqualValues(t, 0, n, "删除用户级联删除会话")
}

func TestStore_Ping与连接池上限(t *testing.T) {
	s := storetest.NewStore(t)
	require.NoError(t, s.Ping(ctx(t)))
	assert.Equal(t, storetest.MaxConns, s.SQLDB().Stats().MaxOpenConnections)
}

func TestStore_Open无法连接时返回错误且不泄漏密码(t *testing.T) {
	_, err := store.Open(ctx(t), store.Config{
		DatabaseURL: "postgres://u:SENTINEL-RAW-7f3a@127.0.0.1:1/none?sslmode=disable&connect_timeout=1",
		MaxConns:    2,
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SENTINEL-RAW-7f3a")
}
