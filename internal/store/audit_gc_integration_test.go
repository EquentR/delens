//go:build integration

package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestAuditSettings_默认值读写更新与通知(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	ss := store.NewSettingsStore(s)
	next, none := listenAll(t, s)

	c := ctx(t)
	got, err := ss.GetAuditSettings(c)
	require.NoError(t, err)
	assert.False(t, got.CaptureTriggeredPayload)
	assert.Equal(t, store.DefaultRetentionLongDays, got.RetentionLongDays)
	assert.Equal(t, store.DefaultRetentionShortDays, got.RetentionShortDays)

	_, err = ss.SetAuditSettings(c, store.AuditSettings{
		CaptureTriggeredPayload: true,
		RetentionLongDays:       90,
		RetentionShortDays:      7,
	})
	require.NoError(t, err)
	assert.Equal(t, "settings", next().Scope)
	none()

	got, err = ss.GetAuditSettings(c)
	require.NoError(t, err)
	assert.True(t, got.CaptureTriggeredPayload)
	assert.Equal(t, 90, got.RetentionLongDays)
	assert.Equal(t, 7, got.RetentionShortDays)

	// 非法天数拒绝，且不改动库内配置。
	_, err = ss.SetAuditSettings(c, store.AuditSettings{
		RetentionLongDays:  -1,
		RetentionShortDays: 7,
	})
	require.Error(t, err)
	none()
}

func TestAuditGCStore_分层清理与载荷联动(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	sink := audit.NewGormSink(s.DB)
	gc := store.NewAuditGCStore(s)
	c := ctx(t)

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	events := []audit.Event{
		{CreatedAt: now.Add(-5 * 24 * time.Hour), TraceID: "short-expired", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort},
		{CreatedAt: now.Add(-1 * 24 * time.Hour), TraceID: "short-keep", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort},
		{CreatedAt: now.Add(-200 * 24 * time.Hour), TraceID: "long-expired", Protocol: domain.ProtocolDecisions, RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierLong},
		{CreatedAt: now.Add(-100 * 24 * time.Hour), TraceID: "long-keep", Protocol: domain.ProtocolDecisions, RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierLong},
	}
	require.NoError(t, sink.WriteBatch(c, events))

	// 插入对应的触发载荷记录：200 天前（应随 long 过期清理）与 100 天前（应保留）。
	require.NoError(t, s.DB.WithContext(c).Exec(`
		INSERT INTO audit_event_payloads (trace_id, created_at, protocol, request_body, truncated)
		VALUES
			('long-expired', ?, 'decisions', '{"raw":"old"}', false),
			('long-keep', ?, 'decisions', '{"raw":"recent"}', false)`,
		now.Add(-200*24*time.Hour), now.Add(-100*24*time.Hour),
	).Error)

	res, err := gc.Execute(c, store.AuditGCParams{
		Now:       now,
		Trigger:   "manual",
		LongDays:  180,
		ShortDays: 3,
		BatchSize: 10,
	})
	require.NoError(t, err)
	assert.False(t, res.SkippedLocked)
	assert.Equal(t, int64(1), res.DeletedShort)
	assert.Equal(t, int64(1), res.DeletedLong)
	assert.Equal(t, int64(1), res.DeletedPayloads)

	var remainingTraces []string
	require.NoError(t, s.DB.WithContext(c).Raw(`SELECT trace_id FROM audit_events ORDER BY trace_id`).Scan(&remainingTraces).Error)
	assert.Equal(t, []string{"long-keep", "short-keep"}, remainingTraces)

	var remainingPayloads []string
	require.NoError(t, s.DB.WithContext(c).Raw(`SELECT trace_id FROM audit_event_payloads ORDER BY trace_id`).Scan(&remainingPayloads).Error)
	assert.Equal(t, []string{"long-keep"}, remainingPayloads)

	st, err := gc.GetStatus(c)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", st.LastStatus)
	assert.Equal(t, "manual", st.LastTrigger)
	assert.Equal(t, int64(1), st.LastDeletedLong)
	assert.Equal(t, int64(1), st.LastDeletedShort)
	assert.Equal(t, int64(1), st.LastDeletedPayloads)
}

func TestAuditGCStore_零天禁用与分批上限(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	sink := audit.NewGormSink(s.DB)
	gc := store.NewAuditGCStore(s)
	c := ctx(t)

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var batch []audit.Event
	for i := 0; i < 5; i++ {
		batch = append(batch, audit.Event{
			CreatedAt:     now.Add(-10 * 24 * time.Hour),
			TraceID:       fmt.Sprintf("s-%d", i),
			Protocol:      domain.ProtocolSystemOne,
			RouteState:    domain.RouteMissBypass,
			RetentionTier: audit.TierShort,
		})
	}
	batch = append(batch, audit.Event{
		CreatedAt:     now.Add(-400 * 24 * time.Hour),
		TraceID:       "l-0",
		Protocol:      domain.ProtocolSystemOne,
		RouteState:    domain.RouteHitUpstream,
		RetentionTier: audit.TierLong,
	})
	require.NoError(t, sink.WriteBatch(c, batch))

	// LongDays=0 禁用长期清理，BatchSize=2 分三批删完 5 条短期日志。
	res, err := gc.Execute(c, store.AuditGCParams{
		Now:        now,
		Trigger:    "scheduled",
		LongDays:   0,
		ShortDays:  3,
		BatchSize:  2,
		BatchPause: 0,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(5), res.DeletedShort)
	assert.Equal(t, int64(0), res.DeletedLong)

	var remainingTraces []string
	require.NoError(t, s.DB.WithContext(c).Raw(`SELECT trace_id FROM audit_events`).Scan(&remainingTraces).Error)
	assert.Equal(t, []string{"l-0"}, remainingTraces)
}

func TestAuditGCStore_AdvisoryLock互斥并发执行(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	gc := store.NewAuditGCStore(s)
	c := ctx(t)

	// 手动在独立连接上占用同一 Advisory Lock，验证 Execute 直接跳过返回 ErrAuditGCAlreadyRunning。
	conn, err := s.SQLDB().Conn(c)
	require.NoError(t, err)
	defer conn.Close()

	var acquired bool
	require.NoError(t, conn.QueryRowContext(c, `SELECT pg_try_advisory_lock($1)`, store.AuditGCAdvisoryLockKey).Scan(&acquired))
	require.True(t, acquired)

	var wg sync.WaitGroup
	wg.Add(1)
	var execErr error
	var execRes store.AuditGCResult
	go func() {
		defer wg.Done()
		execRes, execErr = gc.Execute(context.Background(), store.AuditGCParams{
			Now:       time.Now().UTC(),
			Trigger:   "manual",
			LongDays:  180,
			ShortDays: 3,
		})
	}()
	wg.Wait()

	assert.ErrorIs(t, execErr, store.ErrAuditGCAlreadyRunning)
	assert.True(t, execRes.SkippedLocked)

	_, err = conn.ExecContext(c, `SELECT pg_advisory_unlock($1)`, store.AuditGCAdvisoryLockKey)
	require.NoError(t, err)
}
